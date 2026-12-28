mod admission;
mod config;
mod gateway;
mod managed;
mod state;
mod wire;
mod ws;

fn main() -> anyhow::Result<()> {
    gateway::run()
}
