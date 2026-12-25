mod bpe;
mod split;

#[derive(Clone, Copy, PartialEq, Eq)]
enum Encoding {
    O200k,
    Cl100k,
}

fn count(encoding: Encoding, text: &str, limit: usize) -> usize {
    let ranks = encoding.vocabulary();
    let mut scratch = bpe::Scratch::default();
    let mut total = 0;
    split::chunks(text, limit, |mut chunk| {
        while !chunk.is_empty() {
            let n = encoding.piece_len(chunk);
            assert!(n > 0);
            let (piece, rest) = chunk.split_at(n);
            total += scratch.count(ranks, piece.as_bytes());
            chunk = rest;
        }
    });
    total
}

/// Count ordinary tokens. A zero result for nonempty input requests the Go
/// fallback, including Go's handling of malformed UTF-8.
///
/// # Safety
/// The caller owns `data` and must keep its `len` bytes readable and
/// immutable until this function returns. No pointers escape this call.
#[no_mangle]
pub unsafe extern "C" fn tokenkit_count(
    data: *const u8,
    len: usize,
    cl100k: bool,
    limit: usize,
) -> usize {
    if data.is_null() || len == 0 || len > isize::MAX as usize {
        return 0;
    }
    std::panic::catch_unwind(|| {
        // SAFETY: borrowed only during the synchronous call described above.
        let bytes = unsafe { std::slice::from_raw_parts(data, len) };
        let Ok(text) = std::str::from_utf8(bytes) else {
            return 0;
        };
        let encoding = if cl100k {
            Encoding::Cl100k
        } else {
            Encoding::O200k
        };
        count(encoding, text, limit)
    })
    .unwrap_or(0)
}

/// Estimate with the caller's weights in input order, including repeated
/// fractional additions before Go rounds up. A negative result asks Go to
/// retry. Zero is valid for some families (e.g. spaces in Gemini).
///
/// # Safety
/// The caller must supply len readable bytes and size aligned f64 values.
/// Both ranges are borrowed immutably only for the duration of this call.
#[no_mangle]
pub unsafe extern "C" fn tokenkit_estimate(
    data: *const u8,
    len: usize,
    weights: *const f64,
    size: usize,
) -> f64 {
    if data.is_null() || len == 0 || len > isize::MAX as usize || weights.is_null() || size > 128 {
        return -1.0;
    }
    std::panic::catch_unwind(|| {
        // SAFETY: both slices obey the lifetime and size contract above.
        let bytes = unsafe { std::slice::from_raw_parts(data, len) };
        let weights = unsafe { std::slice::from_raw_parts(weights, size) };
        let Ok(text) = std::str::from_utf8(bytes) else {
            return -1.0;
        };
        let features = include_bytes!(concat!(env!("OUT_DIR"), "/features"));
        let mut total = 0.0;
        let mut previous = None;
        for c in text.chars() {
            // The generator sets the high bit for grouped letters and numbers.
            let feature = features[c as usize];
            if previous != Some(feature) || feature & 0x80 == 0 {
                total += weights[(feature & 0x7f) as usize];
            }
            previous = Some(feature);
        }
        total
    })
    .unwrap_or(-1.0)
}
