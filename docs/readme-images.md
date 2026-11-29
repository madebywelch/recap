# README trace pictures

Run `./scripts/readme-images.sh` on Linux or macOS with Go, Bash, Python 3, and agent-browser with a Chrome or Chromium installation that it can launch. Use `agent-browser install` if you need a browser. The images are captured with headless Chrome. [Capture script](../scripts/readme-images.sh)

The script builds recap and traces the staged Claude Code transcript at UTC on a 24-hour clock. The light picture captures the full 1080 × 1145 CSS pixel viewport. The dark picture crops to Events and Files in a 1160 × 1385 viewport. The terminal picture captures the first 29 lines of text output in a 1080 × 680 viewport. The script runs the command on a pseudo-terminal, then renders its ANSI colors in the browser. All captures use 2× pixel density. The script runs locally and replaces the three trace PNGs in `docs/images/`. [Demo transcript](../testdata/trace-demo.jsonl)
