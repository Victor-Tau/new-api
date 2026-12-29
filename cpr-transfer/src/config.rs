use anyhow::{Result, ensure};
use hyper::http::uri::Authority;
use serde::{Deserialize, Serialize};
use std::{
    net::{IpAddr, SocketAddr},
    path::PathBuf,
    sync::Arc,
};
use tokio_rustls::{
    TlsAcceptor,
    rustls::{
        RootCertStore, ServerConfig,
        pki_types::{CertificateDer, PrivateKeyDer, pem::PemObject},
        server::WebPkiClientVerifier,
    },
};

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Config {
    pub listen: SocketAddr,
    pub transfer_host: String,
    pub origin: String,
    pub origin_host: String,
    client_ca: PathBuf,
    allowed_peer_cert: PathBuf,
    server_cert: PathBuf,
    server_key: PathBuf,
    #[serde(default = "default_raw_mib")]
    max_raw_mib: usize,
    #[serde(default)]
    pub snapshot_bytes: usize,
    #[serde(default = "default_snapshot_ttl")]
    pub snapshot_ttl_ms: u64,
    #[serde(default)]
    pub multi_copy: bool,
    #[serde(default)]
    pub private_ws: bool,
    #[serde(default = "default_ws_limit")]
    pub ws_sessions: usize,
    #[serde(default = "default_h2_limit")]
    pub h2_connections: usize,
    #[serde(default = "default_connection_limit")]
    pub connections: usize,
    #[serde(default)]
    pub chat: bool,
    #[serde(default)]
    pub moved_images: bool,
    #[serde(skip)]
    managed: Option<Transport>,
}

// Only these policy fields may override the read-only operator profile.
// In particular the SSH service user cannot redirect traffic or change TLS.
#[derive(Clone, Copy, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct Transport {
    allow_cache: bool,
    #[serde(default = "default_raw_mib")]
    max_raw_mib: usize,
    max_cache_mib: usize,
    ttl_seconds: u64,
    multi_copy: bool,
    moved_images: bool,
    chat: bool,
    private_ws: bool,
}

fn default_raw_mib() -> usize {
    24
}

fn default_ws_limit() -> usize {
    2
}
fn default_h2_limit() -> usize {
    3
}
fn default_connection_limit() -> usize {
    9
}

fn default_snapshot_ttl() -> u64 {
    60_000
}

fn private(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => {
            v4.is_loopback() || v4.is_private() || (v4.to_bits() & 0xffc0_0000) == 0x6440_0000
        }
        IpAddr::V6(v6) => v6.is_loopback() || v6.is_unique_local(),
    }
}

impl Config {
    pub fn from_args() -> Result<Self> {
        let mut args = std::env::args_os().skip(1);
        ensure!(
            args.next().is_some_and(|v| v == "--config"),
            "expected --config"
        );
        let path = args
            .next()
            .ok_or_else(|| anyhow::anyhow!("missing configuration path"))?;
        ensure!(args.next().is_none(), "unexpected arguments");
        let mut cfg: Self = serde_json::from_slice(&std::fs::read(path)?)?;
        cfg.validate()?;
        if crate::managed::Reporter::from_service().is_some() {
            let policy = std::path::Path::new("transport.json");
            if policy.try_exists()? {
                cfg.apply_transport(&std::fs::read(policy)?)?;
            }
        }
        cfg.validate()?;
        Ok(cfg)
    }

    fn apply_transport(&mut self, bytes: &[u8]) -> Result<()> {
        let policy: Transport = serde_json::from_slice(bytes)?;
        ensure!(
            (1..=64).contains(&policy.max_raw_mib)
                && (1..=128).contains(&policy.max_cache_mib)
                && (1..=60).contains(&policy.ttl_seconds),
            "invalid transport limits"
        );
        self.max_raw_mib = policy.max_raw_mib;
        self.snapshot_bytes = if policy.allow_cache {
            policy.max_cache_mib << 20
        } else {
            0
        };
        self.snapshot_ttl_ms = policy.ttl_seconds * 1000;
        self.multi_copy = policy.multi_copy;
        self.moved_images = policy.moved_images;
        self.chat = policy.chat;
        self.private_ws = policy.private_ws;
        self.managed = Some(policy);
        Ok(())
    }

    pub fn max_raw_bytes(&self) -> usize {
        self.max_raw_mib << 20
    }

    pub fn has_policy(&self) -> bool {
        self.managed.is_some()
    }

    pub fn transport(&self) -> Transport {
        self.managed.unwrap_or(Transport {
            allow_cache: self.snapshot_bytes > 0,
            max_raw_mib: self.max_raw_mib,
            max_cache_mib: if self.snapshot_bytes == 0 {
                128
            } else {
                self.snapshot_bytes.div_ceil(1 << 20)
            },
            ttl_seconds: self.snapshot_ttl_ms.div_ceil(1000),
            multi_copy: self.multi_copy,
            moved_images: self.moved_images,
            chat: self.chat,
            private_ws: self.private_ws,
        })
    }

    pub fn origin_addr(&self) -> Result<SocketAddr> {
        let raw = self
            .origin
            .strip_prefix("http://")
            .ok_or_else(|| anyhow::anyhow!("invalid origin"))?;
        let addr: SocketAddr = raw.parse()?;
        ensure!(
            addr.ip().is_loopback() && addr.port() != 0 && raw == addr.to_string(),
            "origin must be a canonical loopback address with an explicit port"
        );
        Ok(addr)
    }

    fn validate(&self) -> Result<()> {
        self.origin_addr()?;
        ensure!(
            (1..=64).contains(&self.max_raw_mib),
            "invalid raw size limit"
        );
        ensure!(
            (1..=4).contains(&self.ws_sessions)
                && (2..=4).contains(&self.h2_connections)
                && (self.ws_sessions + self.h2_connections + 2..=16).contains(&self.connections),
            "invalid connection limits"
        );
        ensure!(
            private(self.listen.ip()) && self.listen.port() != 0,
            "expected private listener address"
        );
        for host in [&self.transfer_host, &self.origin_host] {
            let authority: Authority = host.parse()?;
            ensure!(
                !host.contains('@') && !authority.host().is_empty(),
                "invalid authority"
            );
        }
        ensure!(
            self.snapshot_bytes <= 128 << 20 && (1..=60000).contains(&self.snapshot_ttl_ms),
            "invalid retention budget"
        );
        Ok(())
    }

    pub fn tls(&self) -> Result<(TlsAcceptor, CertificateDer<'static>)> {
        let mut roots = RootCertStore::empty();
        for ca in CertificateDer::pem_file_iter(&self.client_ca)? {
            roots.add(ca?)?;
        }
        let provider = Arc::new(tokio_rustls::rustls::crypto::ring::default_provider());
        let verifier =
            WebPkiClientVerifier::builder_with_provider(Arc::new(roots), provider.clone())
                .build()?;
        let allowed = CertificateDer::from_pem_file(&self.allowed_peer_cert)?;
        let chain =
            CertificateDer::pem_file_iter(&self.server_cert)?.collect::<Result<Vec<_>, _>>()?;
        let key = PrivateKeyDer::from_pem_file(&self.server_key)?;
        let mut tls = ServerConfig::builder_with_provider(provider)
            .with_protocol_versions(&[&tokio_rustls::rustls::version::TLS13])?
            .with_client_cert_verifier(verifier)
            .with_single_cert(chain, key)?;
        tls.alpn_protocols.push(b"h2".to_vec());
        if self.private_ws {
            tls.alpn_protocols.push(b"http/1.1".to_vec());
        }
        tls.max_early_data_size = 0;
        tls.send_tls13_tickets = 0;
        Ok((TlsAcceptor::from(Arc::new(tls)), allowed))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn managed_policy_only_changes_bounded_transport_fields() {
        let mut cfg: Config =
            serde_json::from_str(include_str!("../deploy/transfer.json")).unwrap();
        let mut policy = serde_json::to_value(cfg.transport()).unwrap();
        assert_eq!(cfg.max_raw_bytes(), 24 << 20);
        policy["max_raw_mib"] = 32.into();
        policy["allow_cache"] = true.into();
        policy["max_cache_mib"] = 32.into();
        policy["ttl_seconds"] = 15.into();
        cfg.apply_transport(policy.to_string().as_bytes()).unwrap();
        assert_eq!(cfg.max_raw_bytes(), 32 << 20);
        assert_eq!(cfg.snapshot_bytes, 32 << 20);
        assert_eq!(cfg.snapshot_ttl_ms, 15000);
        policy["allow_cache"] = false.into();
        cfg.apply_transport(policy.to_string().as_bytes()).unwrap();
        assert_eq!(cfg.snapshot_bytes, 0);
        assert_eq!(cfg.transport().max_cache_mib, 32);
        for (field, value) in [
            ("max_raw_mib", 0),
            ("max_raw_mib", 65),
            ("max_cache_mib", 129),
            ("ttl_seconds", 0),
            ("origin", 1),
        ] {
            let mut invalid = policy.clone();
            invalid[field] = value.into();
            assert!(cfg.apply_transport(invalid.to_string().as_bytes()).is_err());
        }
    }

    #[test]
    fn standalone_and_legacy_limits() {
        let mut legacy_cfg: serde_json::Value =
            serde_json::from_str(include_str!("../deploy/transfer.json")).unwrap();
        legacy_cfg.as_object_mut().unwrap().remove("max_raw_mib");
        let mut cfg: Config = serde_json::from_value(legacy_cfg).unwrap();
        assert_eq!(cfg.max_raw_bytes(), 24 << 20);
        for valid in [1, 64] {
            cfg.max_raw_mib = valid;
            cfg.validate().unwrap();
            assert_eq!(cfg.transport().max_raw_mib, valid);
        }
        let mut legacy = serde_json::to_value(cfg.transport()).unwrap();
        legacy.as_object_mut().unwrap().remove("max_raw_mib");
        cfg.apply_transport(legacy.to_string().as_bytes()).unwrap();
        assert_eq!(cfg.max_raw_bytes(), 24 << 20);
        for invalid in [0, 65, usize::MAX] {
            cfg.max_raw_mib = invalid;
            assert!(cfg.validate().is_err());
        }
    }

    #[test]
    fn only_pinned_origins_and_private_listeners() {
        let mut cfg: Config =
            serde_json::from_str(include_str!("../deploy/transfer.json")).unwrap();
        cfg.validate().unwrap();
        cfg.connections = cfg.ws_sessions + cfg.h2_connections + 1;
        assert!(cfg.validate().is_err());
        cfg.connections = default_connection_limit();
        cfg.listen = "0.0.0.0:8443".parse().unwrap();
        assert!(cfg.validate().is_err());
        for target in [
            "http://example.org:80",
            "http://203.0.113.1:8080",
            "http://127.0.0.1:8080/path",
            "http://user@127.0.0.1:8080",
        ] {
            cfg.origin = target.to_owned();
            assert!(cfg.origin_addr().is_err());
        }
    }
}
