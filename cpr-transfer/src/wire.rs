//! CPR1 frames. Positions in a multi-copy table are measured in decoded literals.
use bytes::Bytes;
use sha2::{Digest, Sha256};
use std::io::Read;

pub const HEADER: usize = 148;
pub const MAX_ZSTD: usize = 16 << 20;
pub type Id = [u8; 16];
pub type Fingerprint = [u8; 32];
pub type Checked<T> = Result<T, &'static str>;
const BAD: &str = "bad_frame";

#[derive(Clone, Copy)]
struct Span {
    offset: usize,
    count: usize,
    head: usize,
}

#[derive(Clone)]
pub struct Frame {
    pub tx: Id,
    pub base: Id,
    pub scope: Fingerprint,
    pub expires: u64,
    pub raw_len: usize,
    pub digest: Fingerprint,
    pub exchange: u8,
    pub no_store: bool,
    compressed: bool,
    wire_len: usize,
    spans: Vec<Span>,
}

fn number(v: &str) -> Checked<usize> {
    if v.is_empty() || !v.bytes().all(|b| b.is_ascii_digit()) {
        return Err(BAD);
    }
    v.parse::<u32>().map(|n| n as usize).map_err(|_| BAD)
}

impl Frame {
    pub fn parse_ws(
        packet: &[u8],
        epoch: Id,
        now: u64,
        multi: bool,
        max_raw: usize,
    ) -> Checked<(Self, usize)> {
        if packet.len() > max_raw + HEADER {
            return Err(BAD);
        }
        let mut header: [u8; HEADER] = packet.get(..HEADER).ok_or(BAD)?.try_into().unwrap();
        let offset = HEADER + header[7] as usize;
        let copies = if header[7] == 0 {
            None
        } else {
            if !multi {
                return Err(BAD);
            }
            header[7] = 0;
            Some(std::str::from_utf8(packet.get(HEADER..offset).ok_or(BAD)?).map_err(|_| BAD)?)
        };
        let frame = Self::parse(
            &header,
            packet.len() - offset + HEADER,
            epoch,
            now,
            copies,
            max_raw,
        )?;
        Ok((frame, offset))
    }

    pub fn parse(
        header: &[u8],
        total: usize,
        epoch: Id,
        now: u64,
        copies: Option<&str>,
        max_raw: usize,
    ) -> Checked<Self> {
        if header.len() != HEADER
            || &header[..4] != b"CPR1"
            || header[4] > 2
            || header[5] > 1
            || header[6] > 1
            || header[7] != 0
        {
            return Err(BAD);
        }
        if header[8..24] != epoch {
            return Err("epoch_changed");
        }
        // The input has already been checked to be exactly HEADER bytes.
        let int = |i: usize| u32::from_be_bytes(header[i..i + 4].try_into().unwrap()) as usize;
        let mut frame = Frame {
            tx: header[24..40].try_into().unwrap(),
            scope: header[40..72].try_into().unwrap(),
            base: header[72..88].try_into().unwrap(),
            expires: u64::from_be_bytes(header[88..96].try_into().unwrap()),
            raw_len: int(96),
            wire_len: int(112),
            digest: header[116..148].try_into().unwrap(),
            exchange: header[6],
            no_store: header[4] == 2,
            compressed: header[5] == 1,
            spans: Vec::new(),
        };
        if frame.tx == [0; 16]
            || frame.scope == [0; 32]
            || frame.expires <= now
            || frame.expires - now > 62000
            || !(1..=max_raw).contains(&frame.raw_len)
            || frame.wire_len.checked_add(HEADER) != Some(total)
        {
            return Err(BAD);
        }

        if header[4] == 1 {
            if frame.base == [0; 16] || frame.exchange != 0 {
                return Err(BAD);
            }
            frame.spans.push(Span {
                offset: int(100),
                count: int(104),
                head: int(108),
            });
            if let Some(extra) = copies {
                for entry in extra.split(';') {
                    if frame.spans.len() >= 4 {
                        return Err(BAD);
                    }
                    let (offset, rest) = entry.split_once(',').ok_or(BAD)?;
                    let (count, head) = rest.split_once(',').ok_or(BAD)?;
                    frame.spans.push(Span {
                        offset: number(offset)?,
                        count: number(count)?,
                        head: number(head)?,
                    });
                }
            }
        } else if frame.base != [0; 16]
            || header[100..112] != [0; 12]
            || copies.is_some()
            || frame.no_store && frame.exchange != 0
        {
            return Err(BAD);
        }

        let mut literal = frame.raw_len;
        let mut previous = 0;
        for s in &frame.spans {
            if s.count == 0
                || s.head < previous
                || s.offset > max_raw
                || s.count > max_raw - s.offset
            {
                return Err(BAD);
            }
            literal = literal.checked_sub(s.count).ok_or(BAD)?;
            previous = s.head;
        }
        if previous > literal {
            return Err(BAD);
        }
        if frame.compressed {
            if frame.wire_len == 0 || frame.wire_len >= literal || frame.wire_len > MAX_ZSTD {
                return Err(BAD);
            }
        } else if frame.wire_len != literal {
            return Err(BAD);
        }
        Ok(frame)
    }

    pub fn identity_no_store(&self) -> bool {
        self.no_store && !self.compressed
    }

    pub fn delta(&self) -> bool {
        !self.spans.is_empty()
    }

    /// Missing bases still require a complete, valid payload before requesting a FULL.
    pub fn restore(
        &self,
        mut payload: &[u8],
        base: Option<&[u8]>,
        cancelled: impl Fn() -> bool,
    ) -> Checked<Option<Bytes>> {
        if payload.len() != self.wire_len {
            return Err(BAD);
        }
        if self.compressed {
            // Reject skippable frames and dictionary ids, even for an absent base.
            if !payload.starts_with(&[0x28, 0xb5, 0x2f, 0xfd])
                || payload.len() < 5
                || payload[4] & 3 != 0
            {
                return Err(BAD);
            }
            let mut decoder = zstd::stream::read::Decoder::with_buffer(payload)
                .map_err(|_| BAD)?
                .single_frame();
            decoder.window_log_max(23).map_err(|_| BAD)?;
            let result = self.assemble(&mut decoder, base, cancelled)?;
            if !decoder.finish().is_empty() {
                return Err(BAD);
            }
            Ok(result)
        } else {
            self.assemble(&mut payload, base, cancelled)
        }
    }

    fn assemble(
        &self,
        source: &mut impl Read,
        base: Option<&[u8]>,
        cancelled: impl Fn() -> bool,
    ) -> Checked<Option<Bytes>> {
        if self.delta() && base.is_none() {
            // Consume and validate all literals before permitting a refill.
            // There is no body to reconstruct, so one scratch block suffices.
            let mut remaining = self.raw_len - self.spans.iter().map(|s| s.count).sum::<usize>();
            let mut scratch = [0; 65536];
            while remaining > 0 {
                let n = remaining.min(scratch.len());
                if cancelled() {
                    return Err("cancelled");
                }
                source.read_exact(&mut scratch[..n]).map_err(|_| BAD)?;
                remaining -= n;
            }
            if source.read(&mut [0]).map_err(|_| BAD)? != 0 {
                return Err(BAD);
            }
            return Ok(None);
        }
        // Hash each restored chunk while it is hot. Even a FULL transfer
        // must pass the final length and digest checks before dispatch.
        let mut hash = Sha256::new();
        let mut restore = |reader: &mut dyn Read, dest: &mut [u8]| -> Checked<()> {
            for part in dest.chunks_mut(65536) {
                if cancelled() {
                    return Err("cancelled");
                }
                reader.read_exact(part).map_err(|_| BAD)?;
                hash.update(part);
            }
            Ok(())
        };
        let mut buf = vec![0; self.raw_len];
        let mut copied = 0;
        let mut cursor = 0;
        for span in &self.spans {
            let start = copied + span.head;
            let end = start + span.count;
            restore(source, &mut buf[cursor..start])?;
            if let Some(snapshot) = base {
                let slice = snapshot
                    .get(span.offset..span.offset + span.count)
                    .ok_or(BAD)?;
                restore(&mut &slice[..], &mut buf[start..end])?;
            }
            cursor = end;
            copied += span.count;
        }
        restore(source, &mut buf[cursor..])?;
        if source.read(&mut [0]).map_err(|_| BAD)? != 0 {
            return Err(BAD);
        }
        if Fingerprint::from(hash.finalize()) != self.digest {
            return Err("bad_digest");
        }
        Ok(Some(buf.into()))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::Value;

    fn vector(key: &str) -> Vec<u8> {
        let data: Value = serde_json::from_str(include_str!("../tests/vectors.json")).unwrap();
        hex::decode(data.pointer(key).unwrap().as_str().unwrap()).unwrap()
    }

    fn decode(data: &[u8], extra: Option<&str>, base: Option<&[u8]>) -> Checked<Option<Bytes>> {
        let expires = u64::from_be_bytes(data[88..96].try_into().unwrap());
        let frame = Frame::parse(
            &data[..HEADER],
            data.len(),
            [b'E'; 16],
            expires - 1,
            extra,
            24 << 20,
        )?;
        frame.restore(&data[HEADER..], base, || false)
    }

    #[test]
    fn shared_vectors() {
        let data: Value = serde_json::from_str(include_str!("../tests/vectors.json")).unwrap();
        let first = data["first"].as_str().unwrap().as_bytes();
        let next = data["next"].as_str().unwrap().as_bytes();
        assert_eq!(
            decode(&vector("/full_hex"), None, None).unwrap().unwrap(),
            first
        );
        assert_eq!(
            decode(&vector("/delta_hex"), None, Some(first))
                .unwrap()
                .unwrap(),
            next
        );
        assert_eq!(
            decode(&vector("/recovery_hex"), None, None)
                .unwrap()
                .unwrap(),
            next
        );
        let x = "x".repeat(65536);
        let y = "y".repeat(40000);
        let first = format!(r#"{{"model":"demo","input":["{x}"],"stream":true}}"#);
        let next = format!(r#"{{"model":"demo","input":["{x}","{y}"],"stream":true}}"#);
        assert_eq!(
            decode(&vector("/zstd/full_hex"), None, None)
                .unwrap()
                .unwrap(),
            first.as_bytes()
        );
        let packet = vector("/zstd/delta_hex");
        assert_eq!(
            decode(&packet, None, Some(first.as_bytes()))
                .unwrap()
                .unwrap(),
            next.as_bytes()
        );
        assert_eq!(decode(&packet, None, None).unwrap(), None);
    }

    #[test]
    fn empty_literal_and_disjoint_spans() {
        let mut frame = vector("/delta_hex");
        frame.truncate(HEADER);
        frame[96..100].copy_from_slice(&4u32.to_be_bytes());
        frame[100..104].copy_from_slice(&2u32.to_be_bytes());
        frame[104..108].copy_from_slice(&2u32.to_be_bytes());
        frame[108..116].fill(0);
        frame[116..148].copy_from_slice(&Sha256::digest(b"cdab"));
        let restored = decode(&frame, Some("0,2,0"), Some(b"abcd"))
            .unwrap()
            .unwrap();
        assert_eq!(restored.as_ref(), b"cdab");
        let expires = u64::from_be_bytes(frame[88..96].try_into().unwrap());
        let mut packet = frame.clone();
        packet[7] = 5;
        packet.extend_from_slice(b"0,2,0");
        let (parsed, offset) =
            Frame::parse_ws(&packet, [b'E'; 16], expires - 1, true, 24 << 20).unwrap();
        assert_eq!(
            parsed
                .restore(&packet[offset..], Some(b"abcd"), || false)
                .unwrap()
                .unwrap()
                .as_ref(),
            b"cdab"
        );
        assert!(Frame::parse_ws(&packet, [b'E'; 16], expires - 1, false, 24 << 20).is_err());
        packet[7] = 6;
        assert!(Frame::parse_ws(&packet, [b'E'; 16], expires - 1, true, 24 << 20).is_err());
        for invalid in [
            "0,2,1",
            "0,3,0",
            "3,2,0",
            "2,0,0",
            "4294967295,2,0",
            "0,2,0;",
        ] {
            assert!(decode(&frame, Some(invalid), Some(b"abcd")).is_err());
        }
    }

    #[test]
    fn compressed_headers_cannot_exceed_the_configured_raw_limit() {
        let mut data = vector("/zstd/full_hex");
        let now = u64::from_be_bytes(data[88..96].try_into().unwrap()) - 1;
        let epoch = [b'E'; 16];
        let limit = 32usize << 20;
        data[96..100].copy_from_slice(&(limit as u32).to_be_bytes());
        assert!(Frame::parse(&data[..HEADER], data.len(), epoch, now, None, limit).is_ok());
        assert!(Frame::parse_ws(&data, epoch, now, false, limit).is_ok());
        data[96..100].copy_from_slice(&(limit as u32 + 1).to_be_bytes());
        assert!(Frame::parse(&data[..HEADER], data.len(), epoch, now, None, limit).is_err());
        assert!(Frame::parse_ws(&data, epoch, now, false, limit).is_err());
        data[112..116].copy_from_slice(&(MAX_ZSTD as u32 + 1).to_be_bytes());
        assert!(
            Frame::parse(
                &data[..HEADER],
                HEADER + MAX_ZSTD + 1,
                epoch,
                now,
                None,
                64 << 20
            )
            .is_err()
        );
    }

    #[test]
    fn invalid_frames_fail_closed() {
        for i in [0, 4, 5, 6, 7, 8, 72, 96, 100, 104, 108, 112, 116, 148] {
            let mut buf = vector("/full_hex");
            buf[i] ^= 0xff;
            assert!(decode(&buf, None, None).is_err(), "byte {i}");
        }
        let orig = vector("/zstd/delta_hex");
        for tail in [&orig[HEADER..], &[0][..]] {
            let mut buf = orig.clone();
            buf.extend_from_slice(tail);
            let n = (buf.len() - HEADER) as u32;
            buf[112..116].copy_from_slice(&n.to_be_bytes());
            assert!(decode(&buf, None, None).is_err());
        }
        let mut buf = orig;
        buf.pop();
        let n = (buf.len() - HEADER) as u32;
        buf[112..116].copy_from_slice(&n.to_be_bytes());
        assert!(decode(&buf, None, None).is_err());
        let mut buf = vector("/zstd/delta_hex");
        buf[HEADER + 5] = 0x80;
        assert!(decode(&buf, None, None).is_err());
    }
}
