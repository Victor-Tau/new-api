use std::process::Command;

fn main() {
    for input in [
        "generate.go",
        "../go.mod",
        "../go.sum",
        "../internal/feature",
    ] {
        println!("cargo:rerun-if-changed={input}");
    }

    // Keep the tokenizer data tied to the standalone Go module, even when
    // building the gateway inside a workspace.
    let status = Command::new("go")
        .args(["run", "-mod=readonly", "generate.go"])
        .env("GOWORK", "off")
        .env("CGO_ENABLED", "0")
        .status()
        .expect("Go is required to export the tokenkit vocabularies");
    assert!(status.success(), "failed to export tokenizer data");
}
