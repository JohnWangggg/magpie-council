# magpie-council (npm Binary Launcher)

Zero-dependency npm launcher for the [`magpie-council`](https://github.com/JohnWangggg/magpie-council) Go single-binary MCP Server, CLI, and local Web UI for [Magpie](https://usemagpie.ai).

## Usage

```bash
# Run the stdio MCP server (used by Magpie Library › MCP / Claude / Codex / OMP)
npx -y magpie-council mcp

# Run CLI commands directly
npx -y magpie-council providers
npx -y magpie-council run -p auto "Evaluate caching strategy"
npx -y magpie-council ui --addr 127.0.0.1:3497
```

On first run, this launcher reuses any matching `magpie-council` binary on `PATH` or downloads the matching platform release from GitHub Releases, verifies its SHA-256 digest against `checksums.txt`, and caches it under `~/.cache/magpie-council/`.

## License

MIT — see [`LICENSE`](LICENSE).
