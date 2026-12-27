use anyhow::{Result, ensure};
use hyper::http::uri::Authority;
use serde::Deserialize;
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
    #[serde(default)]
    pub snapshot_bytes: usize,
    #[serde(default = "default_snapshot_ttl")]
    pub snapshot_ttl_ms: u64,
    #[serde(default)]
    pub multi_copy: bool,
    #[serde(default)]
    pub private_ws: bool,
    #[serde(default)]
    pub chat: bool,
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
        let cfg: Self = serde_json::from_slice(&std::fs::read(path)?)?;
        cfg.validate()?;
        Ok(cfg)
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
    fn only_pinned_origins_and_private_listeners() {
        let mut cfg: Config =
            serde_json::from_str(include_str!("../deploy/transfer.json")).unwrap();
        cfg.validate().unwrap();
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
