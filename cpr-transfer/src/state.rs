//! A process has exactly one authorized peer and one immutable origin.
//! Replacing either requires restarting, which gives the service a new epoch.
use crate::wire::{Checked, Fingerprint, Frame, Id};
use bytes::Bytes;
use hyper::HeaderMap;
use sha2::{Digest, Sha256};
use std::{
    collections::{HashMap, VecDeque, hash_map::Entry},
    sync::{Arc, Weak},
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

pub fn random_id() -> Id {
    loop {
        let mut id = [0; 16];
        getrandom::fill(&mut id).expect("operating system random source unavailable");
        if id != [0; 16] {
            return id;
        }
    }
}

pub fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub struct Owner {
    scope: Fingerprint,
    credential: Fingerprint,
    path: &'static str,
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub struct Binding {
    pub owner: Owner,
    headers: Fingerprint,
    raw_len: usize,
    digest: Fingerprint,
    expires: u64,
}

impl Binding {
    // A WebSocket baseline belongs to one connection even when a caller
    // reuses the same scope on another socket with identical headers.
    pub fn for_ws(frame: &Frame, headers: &HeaderMap, secret: Id, session: Id) -> Self {
        let mut binding = Self::new(frame, "ws", headers, secret);
        let mut hash = Sha256::new();
        hash.update(session);
        hash.update(frame.scope);
        binding.owner.scope = hash.finalize().into();
        binding
    }

    pub fn new(frame: &Frame, path: &'static str, headers: &HeaderMap, secret: Id) -> Self {
        let mut hash = Sha256::new();
        hash.update(secret);
        hash.update(headers["authorization"].as_bytes());
        let credential = hash.finalize_reset().into();
        hash.update(secret);
        let mut names = headers.keys().collect::<Vec<_>>();
        names.sort_unstable_by(|a, b| a.as_str().cmp(b.as_str()));
        for name in names {
            for value in headers.get_all(name).iter() {
                for field in [name.as_str().as_bytes(), value.as_bytes()] {
                    hash.update((field.len() as u64).to_be_bytes());
                    hash.update(field);
                }
            }
        }
        Self {
            owner: Owner {
                scope: frame.scope,
                credential,
                path,
            },
            headers: hash.finalize().into(),
            raw_len: frame.raw_len,
            digest: frame.digest,
            expires: frame.expires,
        }
    }
}

#[derive(PartialEq, Eq)]
enum Phase {
    Receiving,
    NeedFull,
    Forwarding,
}

struct Transaction {
    binding: Binding,
    phase: Phase,
    active: Weak<()>,
}

struct Snapshot {
    owner: Owner,
    id: Id,
    expires: Instant,
    body: Bytes,
    // A CPU worker may still hold an evicted snapshot.
    _charge: OwnedSemaphorePermit,
}

pub struct Store {
    transactions: HashMap<Id, Transaction>,
    snapshots: VecDeque<Arc<Snapshot>>,
    capacity: usize,
    cache: Arc<Semaphore>,
    high_water_time: u64,
    pub generation: u64,
}

pub struct Reference(Arc<Snapshot>);

impl Reference {
    pub fn bytes(&self) -> &[u8] {
        &self.0.body
    }
}

impl Store {
    pub fn new(capacity: usize) -> Self {
        Self {
            transactions: HashMap::new(),
            snapshots: VecDeque::new(),
            capacity,
            cache: Arc::new(Semaphore::new(capacity)),
            high_water_time: 0,
            generation: 0,
        }
    }

    pub fn cleanup(&mut self, now: u64, instant: Instant) {
        self.high_water_time = self.high_water_time.max(now);
        self.transactions.retain(|_, tx| {
            tx.binding.expires > self.high_water_time || tx.active.strong_count() > 0
        });
        self.snapshots.retain(|s| s.expires > instant);
    }

    pub fn clear(&mut self) {
        self.generation += 1;
        self.snapshots.clear();
    }

    pub fn stats(&self) -> (usize, usize, usize) {
        (
            self.transactions.len(),
            self.snapshots.len(),
            self.capacity - self.cache.available_permits(),
        )
    }

    /// The winner holds the only right to advance this exchange. Early exits
    /// deliberately leave an unclaimable transaction until its wire deadline.
    pub fn claim(
        &mut self,
        frame: &Frame,
        binding: Binding,
        now: u64,
    ) -> Checked<Option<Reference>> {
        self.high_water_time = self.high_water_time.max(now);
        if frame.expires <= self.high_water_time {
            return Err("expired");
        }
        let full = self.transactions.len() >= 16384;
        match self.transactions.entry(frame.tx) {
            Entry::Vacant(entry) if frame.exchange == 0 => {
                if full {
                    return Err("busy");
                }
                entry.insert(Transaction {
                    binding,
                    phase: Phase::Receiving,
                    active: Weak::new(),
                });
            }
            Entry::Occupied(mut entry)
                if frame.exchange == 1
                    && entry.get().phase == Phase::NeedFull
                    && entry.get().binding == binding =>
            {
                entry.get_mut().phase = Phase::Receiving;
            }
            _ => return Err("duplicate_tx"),
        }
        if !frame.delta() {
            return Ok(None);
        }
        let Some(snapshot) = self.snapshots.iter().find(|s| s.id == frame.base) else {
            return Ok(None);
        };
        if snapshot.owner != binding.owner {
            return Err("scope_denied");
        }
        Ok((snapshot.expires > Instant::now()).then(|| Reference(snapshot.clone())))
    }

    pub fn verified(&mut self, frame: &Frame, missing: bool, now: u64) -> Checked<Arc<()>> {
        self.high_water_time = self.high_water_time.max(now);
        let tx = self.transactions.get_mut(&frame.tx).ok_or("expired")?;
        if frame.expires <= self.high_water_time || tx.phase != Phase::Receiving {
            return Err("expired");
        }
        tx.phase = if missing {
            if !frame.delta() || frame.exchange != 0 {
                return Err("bad_frame");
            }
            Phase::NeedFull
        } else {
            Phase::Forwarding
        };
        // A long-running stream can outlive the ingress replay deadline.
        let lease = Arc::new(());
        tx.active = Arc::downgrade(&lease);
        Ok(lease)
    }

    pub fn publish(
        &mut self,
        owner: Owner,
        body: Bytes,
        ttl: Duration,
        generation: u64,
    ) -> Option<Id> {
        if body.len() > self.capacity || self.generation != generation || ttl.is_zero() {
            return None;
        }
        let id = random_id();
        if self.snapshots.iter().any(|s| s.id == id) {
            return None;
        }
        let key_bytes: usize = self
            .snapshots
            .iter()
            .filter(|s| s.owner.credential == owner.credential)
            .map(|s| s.body.len())
            .sum();
        let mut used = key_bytes;
        while used + body.len() > 48 << 20 {
            let i = self
                .snapshots
                .iter()
                .position(|s| s.owner.credential == owner.credential)?;
            used -= self.snapshots.remove(i)?.body.len();
        }
        while self.cache.available_permits() < body.len() || self.snapshots.len() >= 2048 {
            self.snapshots.pop_front()?;
        }
        let charge = self
            .cache
            .clone()
            .try_acquire_many_owned(body.len() as u32)
            .ok()?;
        self.snapshots.push_back(Arc::new(Snapshot {
            owner,
            id,
            body,
            expires: Instant::now() + ttl,
            _charge: charge,
        }));
        Some(id)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::wire::HEADER;

    fn request(key: &str) -> Frame {
        let data: serde_json::Value =
            serde_json::from_str(include_str!("../tests/vectors.json")).unwrap();
        let packet = hex::decode(data[key].as_str().unwrap()).unwrap();
        let expires = u64::from_be_bytes(packet[88..96].try_into().unwrap());
        Frame::parse(
            &packet[..HEADER],
            packet.len(),
            [b'E'; 16],
            expires - 1,
            None,
            24 << 20,
        )
        .unwrap()
    }

    fn identity(f: &Frame) -> Binding {
        let mut headers = HeaderMap::new();
        headers.insert("authorization", "Bearer dummy".parse().unwrap());
        Binding::new(f, "/v1/responses", &headers, [7; 16])
    }

    #[test]
    fn miss_is_claimable_once_with_all_original_bindings() {
        let delta = request("delta_hex");
        let recovery = request("recovery_hex");
        let mut store = Store::new(64);
        let binding = identity(&delta);
        let now = delta.expires - 1;
        assert!(store.claim(&recovery, binding, now).is_err());
        assert!(store.claim(&delta, binding, now).unwrap().is_none());
        assert!(store.claim(&delta, binding, now).is_err());
        store.verified(&delta, true, now).unwrap();
        let mut changed = binding;
        changed.headers[0] ^= 1;
        assert!(store.claim(&recovery, changed, now).is_err());
        assert!(store.claim(&recovery, identity(&recovery), now).is_ok());
        assert!(store.claim(&recovery, binding, now).is_err());
        let lease = store.verified(&recovery, false, now).unwrap();
        assert!(store.claim(&recovery, binding, now).is_err());
        store.cleanup(delta.expires, Instant::now());
        assert_eq!(store.stats().0, 1);
        drop(lease);
        store.cleanup(delta.expires, Instant::now());
        assert_eq!(store.stats().0, 0);
        assert!(store.claim(&delta, binding, now).is_err());
    }

    #[test]
    fn scopes_eviction_and_revocation() {
        let mut delta = request("delta_hex");
        let binding = identity(&delta);
        let now = delta.expires - 1;
        let mut store = Store::new(3);
        let ttl = Duration::from_secs(60);
        let insert = |s: &mut Store| s.publish(binding.owner, Bytes::from_static(b"abc"), ttl, 0);
        delta.base = insert(&mut store).unwrap();
        let mut other = binding;
        other.owner.scope[0] ^= 1;
        assert!(matches!(
            store.claim(&delta, other, now),
            Err("scope_denied")
        ));
        delta.tx[1] += 1;
        let reference = store.claim(&delta, binding, now).unwrap().unwrap();
        assert!(insert(&mut store).is_none());
        assert_eq!(reference.bytes(), b"abc");
        drop(reference);
        assert!(insert(&mut store).is_some());
        delta.tx[1] += 1;
        assert!(store.claim(&delta, binding, now).unwrap().is_none());
        store.cleanup(now, Instant::now() + ttl);
        assert_eq!(store.stats().1, 0);
        store.clear();
        assert!(insert(&mut store).is_none());
    }
}
