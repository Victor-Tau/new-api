// The execution plan selects the adapter. Only an endpoint of that protocol
// can be dispatched, regardless of the routing metadata provided by a site.
use serde::Deserialize;

#[derive(Deserialize)]
struct Route {
    path: String,
}

fn model(name: &str) -> bool {
    !name.is_empty() && !name.contains(['/', '?', '#', ':', '\\'])
}

fn gemini(path: &str) -> bool {
    if let Some(name) = path
        .strip_prefix("/v1/engines/")
        .and_then(|p| p.strip_suffix("/embeddings"))
    {
        return model(name);
    }
    let Some((name, action)) = path
        .strip_prefix("/v1/models/")
        .or_else(|| path.strip_prefix("/v1beta/models/"))
        .and_then(|p| p.split_once(':'))
    else {
        return false;
    };
    model(name)
        && matches!(
            action,
            "generateContent"
                | "streamGenerateContent"
                | "embedContent"
                | "batchEmbedContents"
                | "predict"
        )
}

fn allows(protocol: &str, path: &str) -> bool {
    match protocol {
        "openai" => matches!(
            path,
            "/v1/chat/completions" | "/v1/completions" | "/v1/moderations"
        ),
        "openai_responses" => path == "/v1/responses",
        "openai_responses_compaction" => path == "/v1/responses/compact",
        "openai_alpha_search" => path == "/v1/alpha/search",
        "deepseek_tools" => matches!(path, "/v1/tools/search" | "/v1/tools/fetch"),
        "claude" => path == "/v1/messages",
        "embedding" => path == "/v1/embeddings",
        "rerank" => path == "/v1/rerank",
        "gemini" => gemini(path),
        "openai_audio" => matches!(
            path,
            "/v1/audio/speech" | "/v1/audio/translations" | "/v1/audio/transcriptions"
        ),
        "openai_image" => matches!(
            path,
            "/v1/images/generations" | "/v1/images/edits" | "/v1/edits"
        ),
        _ => false,
    }
}

pub fn dispatch(protocol: &str, wire: &[u8], limit: u64) -> Option<usize> {
    let length = u32::from_be_bytes(wire.get(..4)?.try_into().ok()?) as usize;
    let payload = length.checked_add(4)?;
    if payload > 1 << 20 || payload >= wire.len() || (wire.len() - payload) as u64 > limit {
        return None;
    }
    let route: Route = serde_json::from_slice(&wire[4..payload]).ok()?;
    allows(protocol, &route.path).then_some(payload)
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn adapter_requires_its_own_endpoint() {
        for (format, path) in [
            ("claude", "/v1/messages"),
            ("gemini", "/v1beta/models/gemini:generateContent"),
            ("gemini", "/v1/engines/X/embeddings"),
            ("openai_image", "/v1/images/edits"),
            ("openai_audio", "/v1/audio/transcriptions"),
            ("openai_responses", "/v1/responses"),
            ("deepseek_tools", "/v1/tools/fetch"),
        ] {
            assert!(allows(format, path));
            assert!(!allows("openai", path));
        }
        assert!(!allows("gemini", "/v1/models/a/b:generateContent"));
        assert!(!allows("openai", "/v1/chat/completions?x=1"));
        assert!(!allows("gemini", "/v1beta/models/x:predictLongRunning"));
    }
    #[test]
    fn binary_length_and_body_limit_are_checked_before_dispatch() {
        let route = br#"{"path":"/v1/messages"}"#;
        let mut wire = (route.len() as u32).to_be_bytes().to_vec();
        wire.extend_from_slice(route);
        assert_eq!(dispatch("claude", &wire, 100), None);
        wire.extend_from_slice(&[0, 255, 42]);
        assert_eq!(dispatch("claude", &wire, 3), Some(route.len() + 4));
        assert_eq!(dispatch("claude", &wire, 2), None);
        assert_eq!(dispatch("openai", &wire, 3), None);
        wire[..4].fill(255);
        assert_eq!(dispatch("claude", &wire, 3), None);
    }
}
