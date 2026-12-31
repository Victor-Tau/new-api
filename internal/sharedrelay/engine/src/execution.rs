use crate::{
    admission::{Gateway, Plan},
    journal,
};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{fs, io, path::Path};

// The host supplies normalized identities and an authenticated body digest.
// Raw prompts and provider credentials never enter the recovery state.
#[derive(Deserialize)]
pub struct Start {
    plan: Plan,
    record: Value,
}

fn same_reference(a: &Value, b: &Value) -> bool {
    [
        "domain",
        "site_id",
        "attempt_id",
        "request_id",
        "plan_id",
        "settlement_id",
    ]
    .iter()
    .all(|k| {
        let key = *k;
        !a[key].is_null() && a[key] == b[key]
    })
}

fn read(path: &Path) -> Result<Option<Value>, i32> {
    match fs::read(path) {
        Ok(data) => serde_json::from_slice(&data).map(Some).map_err(|_| 503),
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(None),
        Err(_) => Err(503),
    }
}

// Yield only after durable admission. Running the existing adapter between
// begin and finish lets Go park it on network I/O without pinning an OS
// thread for the lifetime of an SSE stream.
impl Gateway {
    pub fn begin(&self, path: &Path, start: Start, now: i64) -> Result<Value, i32> {
        self.start_with(path, start, now, journal::commit)
    }

    fn start_with<F>(&self, path: &Path, start: Start, now: i64, persist: F) -> Result<Value, i32>
    where
        F: FnOnce(&Path, &[u8], bool) -> io::Result<()>,
    {
        let Start { plan, mut record } = start;
        if let Some(old) = read(path)? {
            if old["fingerprint"] != record["fingerprint"]
                || !same_reference(&old["result"], &record["result"])
                || (old["pending"] == true
                    && old["deadline"].as_i64().ok_or(409i32)?.saturating_add(60) >= now)
            {
                return Err(409);
            }
            return Ok(json!({"record":old}));
        }
        let deadline = record["deadline"].as_i64().ok_or(400i32)?;
        let op = if record["task"].is_null() {
            "execute"
        } else {
            "task"
        };
        let accepted = match self.apply(op, plan.clone(), now, deadline) {
            Ok(authorized) => {
                record["pending"] = true.into();
                record["result"]["status"] = "unknown".into();
                Some(authorized)
            }
            Err(429) => None,
            Err(status) => return Err(status),
        };
        let data = serde_json::to_vec(&record).map_err(|_| 503)?;
        if persist(path, &data, true).is_err() {
            if accepted.is_some() {
                let _ = self.apply("release", plan, 0, 0);
            }
            return Err(503);
        }
        Ok(json!({"record":record,"plan":accepted,"run":accepted.is_some()}))
    }
}

// A successful task can add its upstream ID, never change its account,
// driver or site. Other results must retain the entire pending binding.
fn same_task(old: &Value, record: &Value) -> bool {
    let task = &record["task"];
    if task.is_null() || record["result"]["status"] != "completed" {
        return old["task"] == *task;
    }
    if task["UpstreamTaskID"].as_str().is_none_or(str::is_empty)
        || old["task"]["UpstreamTaskID"] != ""
    {
        return false;
    }
    let mut binding = task.clone();
    binding["UpstreamTaskID"] = "".into();
    old["task"] == binding
}

// Keep pending evidence intact on an invalid result.
pub fn finish(path: &Path, record: Value) -> Result<Value, i32> {
    let old = read(path)?.ok_or(409i32)?;
    let receipt = &record["result"];
    if old["pending"] != true
        || record["pending"] == true
        || old["fingerprint"] != record["fingerprint"]
        || old["deadline"] != record["deadline"]
        || !same_reference(&old["result"], receipt)
        || old["result"]["event_id"] != receipt["event_id"]
        || !same_task(&old, &record)
        || !matches!(
            receipt["status"].as_str(),
            Some("completed" | "declined" | "unknown")
        )
    {
        return Err(409);
    }
    let data = serde_json::to_vec(&record).map_err(|_| 503)?;
    journal::commit(path, &data, false).map_err(|_| 503)?;
    Ok(Value::Null)
}

// High bit marks a JSON control record. Data bytes stay in the adapter's
// original slice and follow this prefix without re-encoding or copying.
pub fn prefix(control: &[u8], size: usize) -> Result<Vec<u8>, i32> {
    if control.len() > 1 << 20 || size > 32 << 20 || control.is_empty() && size == 0 {
        return Err(400);
    }
    let mut header = Vec::with_capacity(8 + control.len());
    if !control.is_empty() {
        header.extend_from_slice(&((1 << 31) | control.len() as u32).to_be_bytes());
        header.extend_from_slice(control);
    }
    if size > 0 {
        header.extend_from_slice(&(size as u32).to_be_bytes());
    }
    Ok(header)
}

#[cfg(test)]
mod tests {
    use super::*;
    fn input(g: &Gateway, id: &str) -> Start {
        let plan: Plan = serde_json::from_value(json!({
            "domain":"retail","site_id":1,"request_id":"r","attempt_id":id,
            "model":"m","channel_id":1,"policy_version":1,"stream":false,
            "digest":"hash","plan_id":"p","expires_at":120
        }))
        .unwrap();
        g.apply("reserve", plan.clone(), 100, 0).unwrap();
        let record = json!({"deadline":130,"fingerprint":"fp","result":{
            "domain":"retail","site_id":1,"request_id":"r","attempt_id":id,
            "plan_id":"p","settlement_id":"s","event_id":"e","status":"declined"
        }});
        Start { plan, record }
    }

    #[test]
    fn persist_does_not_hold_admission_mutex() {
        let g = Gateway::default();
        let dir = std::env::temp_dir().join(format!("relay-claim-{}", std::process::id()));
        fs::create_dir(&dir).unwrap();
        let first = input(&g, "a");
        let path = dir.join("b");
        let second = input(&g, "b");
        let duplicate = Start {
            plan: second.plan.clone(),
            record: second.record.clone(),
        };
        let result = g.start_with(&dir.join("a"), first, 100, |_, _, _| {
            let admitted = g.begin(&path, second, 100).unwrap();
            assert_eq!(admitted["run"], true);
            assert_eq!(g.begin(&path, duplicate, 101), Err(409));
            let mut final_record = admitted["record"].clone();
            final_record.as_object_mut().unwrap().remove("pending");
            finish(&path, final_record).unwrap();
            Err(io::ErrorKind::PermissionDenied.into())
        });
        assert_eq!(result, Err(503));
        fs::remove_file(path).unwrap();
        fs::remove_dir(dir).unwrap();
    }

    #[test]
    fn data_bytes_never_enter_a_control_frame() {
        assert_eq!(
            prefix(b"{}", 3).unwrap(),
            [128, 0, 0, 2, 123, 125, 0, 0, 0, 3]
        );
        assert_eq!(prefix(&[], 300).unwrap(), [0, 0, 1, 44]);
        assert!(prefix(&[], 0).is_err());
        assert!(prefix(&[], (32 << 20) + 1).is_err());
    }

    #[test]
    fn completed_task_cannot_change_provider_binding() {
        let pending = json!({"task":{"SiteID":1, "KeyDigest":"a", "UpstreamTaskID":""}});
        let mut result = pending.clone();
        result["result"] = json!({"status":"completed"});
        assert!(!same_task(&pending, &result));
        result["task"]["UpstreamTaskID"] = "task-1".into();
        assert!(same_task(&pending, &result));
        result["task"]["KeyDigest"] = "b".into();
        assert!(!same_task(&pending, &result));
    }
}
