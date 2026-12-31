// Only in-memory checks run while a gateway is locked. Persistence belongs
// to journal.rs and is complete before any adapter may contact a provider.
use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
    sync::{
        atomic::{AtomicU64, Ordering},
        Mutex,
    },
    time::Instant,
};

#[derive(Clone, PartialEq, Serialize, Deserialize, Debug, Default)]
pub struct Plan {
    domain: String,
    site_id: i64,
    request_id: String,
    attempt_id: String,
    model: String,
    channel_id: i64,
    policy_version: i64,
    stream: bool,
    #[serde(default)]
    protocol: String,
    digest: String,
    plan_id: String,
    expires_at: i64,
}

impl Plan {
    fn same_candidate(&self, other: &Plan) -> bool {
        self.domain == other.domain
            && self.attempt_id == other.attempt_id
            && self.site_id == other.site_id
            && self.request_id == other.request_id
            && self.digest == other.digest
            && self.model == other.model
            && self.channel_id == other.channel_id
            && self.policy_version == other.policy_version
            && self.stream == other.stream
            && self.protocol == other.protocol
    }
}

#[derive(Default)]
struct Counts {
    sites: HashMap<i64, usize>,
    total: usize,
}

impl Counts {
    fn full(&self, site: i64, max: usize) -> bool {
        self.total >= 4 * max || self.sites.get(&site).copied().unwrap_or_default() >= max
    }
    fn add(&mut self, site: i64) {
        self.total += 1;
        *self.sites.entry(site).or_default() += 1;
    }
    fn release(&mut self, site: i64) {
        if let Some(n) = self.sites.get_mut(&site) {
            *n -= 1;
            self.total -= 1;
            if *n == 0 {
                self.sites.remove(&site);
            }
        }
    }
}

#[derive(Default)]
struct Domain {
    plans: HashMap<String, Plan>,
    planned: Counts,
    running: Counts,
}

type Decision = Result<Plan, i32>;

impl Domain {
    fn apply(&mut self, op: &str, p: Plan, now: i64, deadline: i64) -> Decision {
        let site = p.site_id;
        if site <= 0 {
            return Err(403);
        }
        if op == "release" {
            self.running.release(site);
            return Err(204);
        }
        // Socket turns and task reads have no pricing reservation to
        // consume. The host supplies the active publication in deadline
        // and the signed grant's version in the candidate. Rechecks on an
        // idle connection neither reserve nor consume an execution slot.
        if matches!(op, "socket" | "recheck" | "task_read") {
            if p.channel_id <= 0
                || p.policy_version <= 0
                || p.policy_version != deadline
                || p.expires_at <= now
            {
                return Err(403);
            }
            if op != "recheck" {
                if self.running.full(site, 32) {
                    return Err(429);
                }
                self.running.add(site);
            }
            return Ok(p);
        }
        let old = self.plans.get(&p.attempt_id);
        if op == "reserve" || op == "task_plan" {
            if (op == "task_plan") != (p.protocol == "relay_task") {
                return Err(403);
            }
            if let Some(old) = old {
                return if op == "reserve" && old.expires_at > now && old.same_candidate(&p) {
                    Ok(old.clone())
                } else {
                    Err(409)
                };
            }
            if self.planned.full(site, 1024) {
                return Err(429);
            }
            self.plans.insert(p.attempt_id.clone(), p.clone());
            self.planned.add(site);
            return Ok(p);
        }
        let old = old.ok_or(409)?;
        if old.plan_id != p.plan_id
            || old.site_id != site
            || old.request_id != p.request_id
            || old.digest != p.digest
        {
            return Err(409);
        }
        let busy = old.expires_at <= now || self.running.full(site, 32);
        if op != "expire" && (op == "task") != (old.protocol == "relay_task") {
            return Err(409);
        }
        match op {
            "midjourney" if busy || !old.same_candidate(&p) => return Err(409),
            "task" if !old.same_candidate(&p) || p.policy_version <= 0 => return Err(409),
            "execute" | "expire" | "midjourney" | "task" => {}
            _ => return Err(400),
        }
        let old = self.plans.remove(&p.attempt_id).ok_or(409)?;
        self.planned.release(site);
        if op == "expire" {
            return Err(204);
        }
        // The host durably records a definitive decline even on overload.
        let limit = if op == "task" { 600 } else { 300 };
        if busy || (op != "midjourney" && (deadline <= now || deadline > now.saturating_add(limit)))
        {
            return Err(429);
        }
        self.running.add(site);
        Ok(old)
    }
}

#[derive(Default)]
pub struct Gateway {
    retail: Mutex<Domain>,
    enterprise: Mutex<Domain>,
    wait_ns: AtomicU64,
}

impl Gateway {
    pub fn apply(&self, op: &str, p: Plan, now: i64, deadline: i64) -> Decision {
        let domain = match p.domain.as_str() {
            "retail" => &self.retail,
            "enterprise" => &self.enterprise,
            _ => return Err(403),
        };
        let start = Instant::now();
        let mut state = domain.lock().map_err(|_| 503)?;
        self.wait_ns
            .fetch_add(start.elapsed().as_nanos() as u64, Ordering::Relaxed);
        state.apply(op, p, now, deadline)
    }
    pub fn wait(&self) -> u64 {
        self.wait_ns.load(Ordering::Relaxed)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn plan(site: i64, n: usize) -> Plan {
        Plan {
            domain: "retail".into(),
            site_id: site,
            attempt_id: format!("{site}-{n}"),
            expires_at: 200,
            ..Default::default()
        }
    }
    #[test]
    fn capacity_and_isolation() {
        let g = Gateway::default();
        for site in 1..=4 {
            for n in 0..=32 {
                let p = plan(site, n);
                assert_eq!(g.apply("reserve", p.clone(), 100, 0), Ok(p.clone()));
                let res = g.apply("execute", p.clone(), 100, 101);
                if n == 32 {
                    assert_eq!(res, Err(429))
                } else {
                    assert_eq!(res, Ok(p))
                }
            }
        }
        let mut p = plan(5, 1);
        g.apply("reserve", p.clone(), 100, 0).unwrap();
        assert_eq!(g.apply("execute", p.clone(), 100, 101), Err(429));
        p.domain = "enterprise".into();
        g.apply("reserve", p.clone(), 100, 0).unwrap();
        g.apply("execute", p.clone(), 100, 101).unwrap();
        assert_eq!(g.apply("execute", p, 100, 101), Err(409));
    }
    #[test]
    fn stale_plan_and_grant_changes_fail_closed() {
        let g = Gateway::default();
        let p = plan(10, 1);
        g.apply("reserve", p.clone(), 100, 0).unwrap();
        let mut other = p.clone();
        other.digest = "changed".into();
        assert_eq!(g.apply("execute", other, 100, 101), Err(409));
        assert_eq!(g.apply("execute", p.clone(), 200, 201), Err(429));
        assert_eq!(g.apply("execute", p, 100, 101), Err(409));
    }

    #[test]
    fn socket_turns_and_task_reads_share_capacity_but_idle_checks_do_not() {
        let g = Gateway::default();
        let mut p = plan(9, 1);
        p.policy_version = 4;
        p.channel_id = 10;
        assert_eq!(g.apply("socket", p.clone(), 100, 5), Err(403));
        assert_eq!(g.apply("socket", p.clone(), 200, 4), Err(403));
        for _ in 0..32 {
            g.apply("socket", p.clone(), 100, 4).unwrap();
        }
        g.apply("recheck", p.clone(), 100, 4).unwrap();
        assert_eq!(g.apply("task_read", p.clone(), 100, 4), Err(429));
        assert_eq!(g.apply("release", p.clone(), 0, 0), Err(204));
        g.apply("task_read", p.clone(), 100, 4).unwrap();
        assert_eq!(g.apply("socket", p, 100, 4), Err(429));
    }

    #[test]
    fn task_consumes_one_bound_plan_and_keeps_its_own_deadline() {
        let g = Gateway::default();
        let mut p = plan(9, 1);
        p.policy_version = 4;
        p.protocol = "relay_task".into();
        g.apply("task_plan", p.clone(), 100, 0).unwrap();
        assert_eq!(g.apply("task_plan", p.clone(), 100, 0), Err(409));
        assert_eq!(g.apply("execute", p.clone(), 100, 150), Err(409));
        let mut stale = p.clone();
        stale.policy_version += 1;
        assert_eq!(g.apply("task", stale, 100, 700), Err(409));
        g.apply("task", p.clone(), 100, 700).unwrap();
        assert_eq!(g.apply("task", p.clone(), 100, 700), Err(409));
        g.apply("task_plan", p.clone(), 100, 0).unwrap();
        assert_eq!(g.apply("task", p, 100, 701), Err(429));
    }
}
