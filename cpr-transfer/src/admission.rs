//! The measured lease travels with the resource, including detached decoder
//! jobs and HTTP bodies still owned by hyper after an early origin response.
use std::{
    sync::{
        Arc,
        atomic::{AtomicU64, Ordering::Relaxed},
    },
    time::Instant,
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

pub struct Pool {
    slots: Arc<Semaphore>,
    pub limit: usize,
    pub peak: AtomicU64,
    pub refused: AtomicU64,
    pub wait_us: AtomicU64,
    pub held_us: AtomicU64,
    active: AtomicU64,
}

pub struct Lease {
    pool: Arc<Pool>,
    acquired: Instant,
    _permit: OwnedSemaphorePermit,
}

impl Drop for Lease {
    fn drop(&mut self) {
        self.pool
            .held_us
            .fetch_add(self.acquired.elapsed().as_micros() as u64, Relaxed);
        self.pool.active.fetch_sub(1, Relaxed);
    }
}

impl Pool {
    pub fn new(limit: usize) -> Arc<Self> {
        Arc::new(Self {
            slots: Arc::new(Semaphore::new(limit)),
            limit,
            peak: AtomicU64::new(0),
            refused: AtomicU64::new(0),
            wait_us: AtomicU64::new(0),
            held_us: AtomicU64::new(0),
            active: AtomicU64::new(0),
        })
    }

    // Metrics can decrement just before OwnedSemaphorePermit drops. Only the
    // semaphore can tell the single accept loop when to poll the listener.
    pub fn has_capacity(&self) -> bool {
        self.slots.available_permits() != 0
    }

    pub fn current(&self) -> u64 {
        self.active.load(Relaxed)
    }

    fn lease(self: &Arc<Self>, permit: OwnedSemaphorePermit) -> Lease {
        let active = self.active.fetch_add(1, Relaxed) + 1;
        self.peak.fetch_max(active, Relaxed);
        Lease {
            pool: self.clone(),
            acquired: Instant::now(),
            _permit: permit,
        }
    }

    pub fn try_enter(self: &Arc<Self>) -> Option<Lease> {
        match self.slots.clone().try_acquire_owned() {
            Ok(p) => Some(self.lease(p)),
            Err(_) => {
                self.refused.fetch_add(1, Relaxed);
                None
            }
        }
    }

    pub async fn enter(self: &Arc<Self>) -> Lease {
        struct Wait<'a>(&'a Pool, Instant);
        impl Drop for Wait<'_> {
            fn drop(&mut self) {
                self.0
                    .wait_us
                    .fetch_add(self.1.elapsed().as_micros() as u64, Relaxed);
            }
        }
        let _wait = Wait(self, Instant::now());
        self.lease(
            self.slots
                .clone()
                .acquire_owned()
                .await
                .expect("pool never closed"),
        )
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn admission_waits_for_actual_permit_release() {
        let pool = Pool::new(1);
        // Model the gap between recording a completed connection and
        // releasing its semaphore permit, without depending on scheduling.
        let permit = pool.slots.clone().try_acquire_owned().unwrap();
        assert_eq!(pool.current(), 0);
        assert!(!pool.has_capacity());
        let next = pool.enter();
        tokio::pin!(next);
        assert!(futures_util::poll!(&mut next).is_pending());
        drop(permit);
        let lease = next.await;
        assert_eq!(pool.current(), 1);
        assert!(!pool.has_capacity());
        drop(lease);
        assert!(pool.has_capacity());
        assert_eq!(pool.current(), 0);
        assert_eq!(pool.peak.load(Relaxed), 1);
    }
}
