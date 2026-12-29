//! The dedicated systemd user unit owns this private runtime directory.
//! Only lifecycle markers and the existing aggregate counters leave the process.
use crate::state::now_ms;
use serde_json::Value;
use std::{
    fs::{self, OpenOptions},
    io::{self, Write},
    os::unix::fs::OpenOptionsExt,
    path::PathBuf,
};

pub struct Reporter(PathBuf);

impl Reporter {
    pub fn from_service() -> Option<Self> {
        let runtime = PathBuf::from(std::env::var_os("RUNTIME_DIRECTORY")?);
        (runtime.is_absolute() && runtime.ends_with("new-api-cpr")).then_some(Self(runtime))
    }

    pub fn started(&self, epoch: crate::wire::Id) -> io::Result<()> {
        fs::write(self.0.join("epoch"), hex::encode(epoch))
    }

    pub fn sample(&self, mut metrics: Value) -> io::Result<()> {
        self.publish("status-v2", &metrics)?;
        // Older managers require the exact 13-field sample.
        if let Some(fields) = metrics.as_object_mut() {
            fields.remove("raw_bytes");
            fields.remove("wire_bytes");
        }
        self.publish("status", &metrics)
    }

    fn publish(&self, name: &str, metrics: &Value) -> io::Result<()> {
        let tmp = self.0.join("status.tmp");
        let payload = format!("{} {metrics}", std::process::id());
        fs::write(&tmp, payload)?;
        fs::rename(tmp, self.0.join(name))
    }

    pub fn event(&self, event: &'static str) {
        if event == "cache_cleared" {
            // Acknowledge only after Store::clear completed.
            let _ = fs::write(self.0.join("cleared"), b"1");
        }
        let Ok(mut log) = OpenOptions::new()
            .create(true)
            .append(true)
            .mode(0o600)
            .open("events")
        else {
            return;
        };
        if log.metadata().is_ok_and(|m| m.len() > 16384) {
            let _ = log.set_len(0);
        }
        let _ = writeln!(log, "EVENT {} {event}", now_ms() / 1000);
    }
}
