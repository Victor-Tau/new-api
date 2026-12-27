mod config;
mod gateway;
mod state;
mod wire;
mod ws;

fn main() -> anyhow::Result<()> {
    gateway::run()
}
