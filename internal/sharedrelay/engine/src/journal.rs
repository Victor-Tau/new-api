use std::{
    fs::{self, File, OpenOptions},
    io::{self, Write},
    os::unix::fs::OpenOptionsExt,
    path::Path,
    sync::atomic::{AtomicU64, Ordering},
};

static SERIAL: AtomicU64 = AtomicU64::new(0);

// Same directory and JSON schema as Go. A newly created attempt is
// exclusive across threads *and* processes. A failed directory sync leaves
// the pending evidence intact and must never unblock dispatch.
pub fn commit(path: &Path, data: &[u8], first: bool) -> io::Result<()> {
    let dir = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
    let parent = File::open(dir)?;
    let (temp, mut file) = loop {
        let id = SERIAL.fetch_add(1, Ordering::Relaxed);
        let tmp = dir.join(format!(".pending-{}-{id}", std::process::id()));
        match OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&tmp)
        {
            Ok(file) => break (tmp, file),
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists => continue,
            Err(e) => return Err(e),
        }
    };
    let result: io::Result<()> = (|| {
        file.write_all(data)?;
        file.sync_all()?;
        drop(file);
        if first {
            fs::hard_link(&temp, path)?;
        } else {
            fs::rename(&temp, path)?;
        }
        Ok(())
    })();
    if first || result.is_err() {
        let _ = fs::remove_file(temp);
    }
    result?;
    parent.sync_all()
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn exclusive_then_atomic_replace() {
        let dir = std::env::temp_dir().join(format!("relay-test-{}", std::process::id()));
        fs::create_dir(&dir).unwrap();
        let path = dir.join("record");
        commit(&path, b"pending", true).unwrap();
        assert!(commit(&path, b"duplicate", true).is_err());
        assert_eq!(fs::read(&path).unwrap(), b"pending");
        commit(&path, b"final", false).unwrap();
        assert_eq!(fs::read(&path).unwrap(), b"final");
        fs::remove_file(path).unwrap();
        fs::remove_dir(dir).unwrap();
    }
}
