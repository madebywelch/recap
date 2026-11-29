#!/usr/bin/env python3
"""Write testdata/trace-long.jsonl, a staged Claude Code session for the trace page.

The session is synthetic: an agent moves a Go service called harbor from a
home-grown logger to log/slog across about 60 files in about 40 minutes. It
exists to exercise the Files panel on a long run: many files in several
directories, some written many times, and a few writes only guessed from shell
commands. Run it from anywhere; the output is the same every time.
"""

import json
import random
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path

ROOT = "/home/dev/harbor"
SESSION = "5b0c9a7e-3f1d-4c62-9a8e-6d2f41b7c0e3"
MODEL = "claude-sonnet-4-6"
START = datetime(2026, 6, 16, 13, 5, 0, tzinfo=timezone.utc)
rng = random.Random(7)

records = []
clock = START
parent = None
counter = 0
tool_counter = 0
message_counter = 0


def next_id(kind):
    global counter
    counter += 1
    return str(uuid.uuid5(uuid.NAMESPACE_URL, f"recap-long/{kind}/{counter}"))


def stamp():
    return clock.strftime("%Y-%m-%dT%H:%M:%S.") + f"{clock.microsecond // 1000:03d}Z"


def advance(seconds):
    global clock
    clock += timedelta(seconds=seconds)


def record(kind, message, **extra):
    global parent
    uid = next_id(kind)
    line = {
        "parentUuid": parent, "isSidechain": False, "userType": "external", "cwd": ROOT,
        "sessionId": SESSION, "version": "2.1.40", "gitBranch": "slog-migration",
        "uuid": uid, "timestamp": stamp(), "type": kind, "message": message,
    }
    line.update(extra)
    records.append(line)
    parent = uid


def usage(output):
    return {"input_tokens": rng.randint(8, 30), "output_tokens": output,
            "cache_creation_input_tokens": rng.randint(300, 900),
            "cache_read_input_tokens": 4000 + 180 * len(records)}


def assistant(block, output=60):
    global message_counter
    message_counter += 1
    record("assistant", {"role": "assistant", "id": f"msg_long_{message_counter:03d}", "type": "message",
                         "model": MODEL, "content": [block], "usage": usage(output)})


def user(text):
    record("user", {"role": "user", "content": text})


def say(text, pause=4.0):
    advance(pause)
    assistant({"type": "text", "text": text}, output=len(text) // 3)


def think(text, pause=3.0):
    advance(pause)
    assistant({"type": "thinking", "thinking": text, "signature": "staged-signature"}, output=len(text) // 2)


def tool(name, args, result, error=False, took=0.6, pause=3.0, extra=None):
    global tool_counter
    tool_counter += 1
    call = f"toolu_long_{tool_counter:03d}"
    advance(pause)
    assistant({"type": "tool_use", "id": call, "name": name, "input": args}, output=rng.randint(50, 140))
    advance(took)
    fields = {"toolUseResult": extra} if extra is not None else {}
    record("user", {"role": "user", "content": [
        {"type": "tool_result", "tool_use_id": call, "content": result, "is_error": error}]}, **fields)


def path(rel):
    return ROOT + "/" + rel


def edit(rel, old, new, start=None, pause=None):
    """Edit one region of a file and return the recorded structured patch."""
    start = start or rng.randint(8, 140)
    old_lines, new_lines = old.split("\n"), new.split("\n")
    lines = ["-" + line for line in old_lines] + ["+" + line for line in new_lines]
    patch = [{"oldStart": start, "oldLines": len(old_lines), "newStart": start,
              "newLines": len(new_lines), "lines": lines}]
    tool("Edit", {"file_path": path(rel), "old_string": old, "new_string": new},
         f"The file {path(rel)} has been updated.", took=rng.uniform(0.3, 0.9),
         pause=pause if pause is not None else rng.uniform(6, 16),
         extra={"filePath": path(rel), "oldString": old, "newString": new,
                "structuredPatch": patch, "userModified": False, "replaceAll": False})


def write(rel, content, pause=None):
    tool("Write", {"file_path": path(rel), "content": content},
         f"File created successfully at: {path(rel)}", took=rng.uniform(0.2, 0.6),
         pause=pause if pause is not None else rng.uniform(10, 24),
         extra={"type": "create", "filePath": path(rel), "content": content, "structuredPatch": []})


def read(rel, lines=60):
    body = "\n".join(f"{n:>5}\t// {rel}" for n in range(1, 4))
    tool("Read", {"file_path": path(rel)}, body + f"\n... {lines} lines", took=0.1, pause=rng.uniform(2, 6))


def bash(command, output="", error=False, took=1.5, pause=None):
    tool("Bash", {"command": command, "description": command.split(" ")[0]}, output, error=error, took=took,
         pause=pause if pause is not None else rng.uniform(4, 10))


def grep(pattern, where="."):
    tool("Grep", {"pattern": pattern, "path": path(where), "output_mode": "files_with_matches"},
         "Found matches", took=0.2, pause=rng.uniform(3, 7))


# The files the refactor touches, grouped the way a Go service lays them out.
handlers = ["accounts", "billing", "health", "invoices", "jobs", "login", "notes", "projects",
            "search", "sessions", "teams", "uploads", "users", "webhooks"]
stores = ["accounts", "invoices", "jobs", "notes", "projects", "teams", "users"]
workers = ["billing", "cleanup", "digest", "export", "reindex", "retry"]
packages = {
    "internal/api": [f"{name}.go" for name in handlers] + ["router.go", "middleware.go", "errors.go"],
    "internal/store": [f"{name}.go" for name in stores] + ["db.go", "migrate.go"],
    "internal/queue/workers": [f"{name}.go" for name in workers],
    "internal/queue": ["queue.go", "scheduler.go"],
    "internal/auth": ["tokens.go", "oauth.go", "session.go"],
    "internal/billing": ["stripe.go", "plans.go"],
    "cmd/harbor": ["main.go", "serve.go", "migrate.go"],
    "cmd/harbor-worker": ["main.go"],
}
call_sites = [d + "/" + f for d, names in packages.items() for f in names]

user("The logs from harbor are a mess. Move every package from internal/logx to log/slog with "
     "structured fields, keep request IDs, and delete logx when nothing uses it. Run the tests as you go.")
think("Start by finding every importer of internal/logx. The API has a request ID middleware that "
      "stores the logger in the context, so that is the piece to design first. Then sweep package by package, "
      "running each package's tests before moving on.", pause=2.5)
say("I'll map where logx is used, add a small slog setup package, then migrate one directory at a time.")
bash("git status --short && git log --oneline -3", "a41c0de Add webhook retries\n9fe1b22 Bump pgx\n31c7d0a Teams API",
     took=0.4)
grep("harbor/internal/logx")
read("internal/logx/logx.go", 212)
read("internal/api/middleware.go", 88)
read("cmd/harbor/main.go", 64)
think("logx.FromContext is called in handlers; slog has no context lookup, so keep a tiny obs.FromContext "
      "that returns *slog.Logger with the request ID already attached.")

obs_log = ("package obs\n\nimport (\n\t\"context\"\n\t\"log/slog\"\n)\n\ntype ctxKey struct{}\n\n"
           "// FromContext returns the request logger, or the default one.\nfunc FromContext(ctx context.Context) *slog.Logger {\n"
           "\tif l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok {\n\t\treturn l\n\t}\n\treturn slog.Default()\n}\n\n"
           "// With stores l in ctx.\nfunc With(ctx context.Context, l *slog.Logger) context.Context {\n"
           "\treturn context.WithValue(ctx, ctxKey{}, l)\n}\n")
write("internal/obs/log.go", obs_log)
write("internal/obs/log_test.go", "package obs\n\nimport (\n\t\"context\"\n\t\"testing\"\n)\n\n"
      "func TestFromContextDefault(t *testing.T) {\n\tif FromContext(context.Background()) == nil {\n"
      "\t\tt.Fatal(\"nil logger\")\n\t}\n}\n")
write("internal/obs/handler.go", "package obs\n\nimport (\n\t\"io\"\n\t\"log/slog\"\n)\n\n"
      "// New returns a JSON logger at the given level.\nfunc New(w io.Writer, level slog.Level) *slog.Logger {\n"
      "\treturn slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level}))\n}\n")
bash("go test ./internal/obs/", "ok  \tgithub.com/dev/harbor/internal/obs\t0.012s", took=3.2)

say("The obs package works. Now the request middleware and the server entry point.")
edit("internal/api/middleware.go", "\tlog := logx.FromContext(r.Context()).With(\"req\", id)\n\tctx := logx.With(r.Context(), log)",
     "\tlog := obs.FromContext(r.Context()).With(slog.String(\"request_id\", id))\n\tctx := obs.With(r.Context(), log)", 31)
edit("internal/api/middleware.go", "\t\"github.com/dev/harbor/internal/logx\"", "\t\"log/slog\"\n\n\t\"github.com/dev/harbor/internal/obs\"", 5)
edit("cmd/harbor/main.go", "\tlog := logx.New(os.Stderr, cfg.LogLevel)\n\tlogx.SetDefault(log)",
     "\tlog := obs.New(os.Stderr, cfg.SlogLevel())\n\tslog.SetDefault(log)", 22)
edit("cmd/harbor/serve.go", "\tlogx.Info(\"listening\", \"addr\", addr)", "\tslog.Info(\"listening\", slog.String(\"addr\", addr))", 40)
edit("internal/obs/log.go", "// With stores l in ctx.", "// With returns a copy of ctx that carries l.", 18)
bash("go build ./... 2>&1 | head -20", "internal/config/config.go:12:2: cfg.SlogLevel undefined", error=True, took=6.1)
think("Config still parses the level into a logx.Level. Add SlogLevel next to it and move the parsing later.")
edit("internal/config/config.go", "func (c Config) LogLevel() logx.Level {",
     "// SlogLevel maps the configured level name to slog.\nfunc (c Config) SlogLevel() slog.Level {\n"
     "\tvar l slog.Level\n\t_ = l.UnmarshalText([]byte(c.Level))\n\treturn l\n}\n\nfunc (c Config) LogLevel() logx.Level {", 48)
edit("internal/config/config_test.go", "func TestDefaults(t *testing.T) {",
     "func TestSlogLevel(t *testing.T) {\n\tif got := (Config{Level: \"warn\"}).SlogLevel(); got != slog.LevelWarn {\n"
     "\t\tt.Fatalf(\"got %v\", got)\n\t}\n}\n\nfunc TestDefaults(t *testing.T) {", 10)
bash("go build ./... && go test ./internal/config/ ./internal/obs/", "ok  \tgithub.com/dev/harbor/internal/config\t0.009s\n"
     "ok  \tgithub.com/dev/harbor/internal/obs\t(cached)", took=8.4)

user("Keep the field names snake_case, our log search depends on it.")
say("Understood. Every field will be snake_case, starting with request_id, which already is.")
edit("internal/obs/log.go", "\treturn slog.Default()", "\treturn slog.Default() // no request logger yet", 15)

# The main sweep: each API handler gets its imports and one or more call sites rewritten.
messages = ["created", "updated", "deleted", "listed", "rejected", "failed", "retrying"]
fields = ["account_id", "invoice_id", "job_id", "note_id", "project_id", "team_id", "user_id", "upload_id"]


def migrate(rel, sites):
    edit(rel, "\t\"github.com/dev/harbor/internal/logx\"", "\t\"github.com/dev/harbor/internal/obs\"", rng.randint(4, 9))
    for _ in range(sites):
        message, field = rng.choice(messages), rng.choice(fields)
        old = f"\tlogx.FromContext(ctx).Infof(\"{message} %s\", id)"
        new = f"\tobs.FromContext(ctx).Info(\"{message}\", slog.String(\"{field}\", id))"
        if rng.random() < 0.3:
            old += "\n\tlogx.FromContext(ctx).Debugf(\"took %v\", time.Since(start))"
            new += "\n\tobs.FromContext(ctx).Debug(\"done\", slog.Duration(\"elapsed\", time.Since(start)))"
        edit(rel, old, new)


say("Starting with the API handlers, smallest first.")
for name in handlers:
    rel = f"internal/api/{name}.go"
    if rng.random() < 0.35:
        read(rel, rng.randint(40, 300))
    migrate(rel, rng.choice([1, 1, 2, 2, 3]) if name not in ("webhooks", "billing") else 5)
    if name in ("login", "uploads", "webhooks"):
        edit(f"internal/api/{name}_test.go", "\tlogx.SetOutput(io.Discard)", "\tslog.SetDefault(slog.New(slog.DiscardHandler))")
    if name == "jobs":
        bash("go test ./internal/api/ -count=1", "--- FAIL: TestJobsCancel (0.01s)\n    jobs_test.go:61: log line missing job_id\nFAIL",
             error=True, took=11.2)
        think("The test greps the captured log for job_id, but cancel logs the id under id. Fix the field, not the test.")
        edit("internal/api/jobs.go", "\tobs.FromContext(ctx).Info(\"cancelled\", slog.String(\"id\", id))",
             "\tobs.FromContext(ctx).Info(\"cancelled\", slog.String(\"job_id\", id))")
        bash("go test ./internal/api/ -count=1 -run Jobs", "ok  \tgithub.com/dev/harbor/internal/api\t0.204s", took=7.5)
    if name == "notes":
        edit("internal/api/router.go", "\tr.Use(logx.Middleware)", "\tr.Use(requestLogger)", 27)
        edit("internal/api/router.go", "\t\"github.com/dev/harbor/internal/logx\"\n", "", 7)

edit("internal/api/errors.go", "\tlogx.FromContext(r.Context()).Errorf(\"handler: %v\", err)",
     "\tobs.FromContext(r.Context()).Error(\"handler failed\", slog.Any(\"err\", err), slog.Int(\"status\", status))", 33)
edit("internal/api/errors.go", "\t\"github.com/dev/harbor/internal/logx\"", "\t\"log/slog\"\n\n\t\"github.com/dev/harbor/internal/obs\"", 4)
for _ in range(4):
    edit("internal/api/router.go", f"\tr.Handle(\"/{rng.choice(handlers)}\", logx.Wrap(h))",
         f"\tr.Handle(\"/{rng.choice(handlers)}\", h)")
bash("go vet ./internal/api/ && go test ./internal/api/ -count=1", "ok  \tgithub.com/dev/harbor/internal/api\t1.882s", took=14.0)
say("The API package is on slog and its tests pass. Next the store and queue packages.")

think("The store logs slow queries with a duration; slog.Duration keeps that as a number in JSON, which is "
      "better for search than the old formatted string.", pause=5)
for name in stores + ["db", "migrate"]:
    migrate(f"internal/store/{name}.go", rng.choice([1, 1, 2]))
edit("internal/store/db.go", "\tlogx.Warnf(\"slow query %s took %v\", q.Name, d)",
     "\tslog.Warn(\"slow query\", slog.String(\"query\", q.Name), slog.Duration(\"elapsed\", d))", 77)
for _ in range(3):
    edit("internal/store/db.go", "\tlogx.Debugf(\"pool %d/%d\", s.InUse, s.Max)",
         "\tslog.Debug(\"pool\", slog.Int(\"in_use\", s.InUse), slog.Int(\"max\", s.Max))")
bash("go test ./internal/store/ -count=1", "ok  \tgithub.com/dev/harbor/internal/store\t3.117s", took=21.0)

for rel in ["internal/queue/queue.go", "internal/queue/scheduler.go"] + [f"internal/queue/workers/{w}.go" for w in workers]:
    migrate(rel, rng.choice([1, 2, 2, 3]))
edit("internal/queue/scheduler.go", "\tlogx.Infof(\"tick %d jobs\", n)", "\tslog.Info(\"tick\", slog.Int(\"jobs\", n))")
edit("cmd/harbor-worker/main.go", "\tlogx.SetDefault(logx.New(os.Stderr, cfg.LogLevel()))",
     "\tslog.SetDefault(obs.New(os.Stderr, cfg.SlogLevel()))", 19)
bash("go test ./internal/queue/... -count=1", "ok  \tgithub.com/dev/harbor/internal/queue\t0.410s\n"
     "ok  \tgithub.com/dev/harbor/internal/queue/workers\t2.006s", took=16.0)

say("Auth and billing log secrets-adjacent values, so I'll check each call by hand.")
for rel in [f"internal/auth/{f}" for f in packages["internal/auth"]] + [f"internal/billing/{f}" for f in packages["internal/billing"]]:
    read(rel, rng.randint(80, 240))
    migrate(rel, 2)
edit("internal/auth/tokens.go", "\tobs.FromContext(ctx).Info(\"issued\", slog.String(\"token\", tok))",
     "\tobs.FromContext(ctx).Info(\"issued\", slog.String(\"token_prefix\", tok[:6]))")
think("The old logger printed whole tokens on issue. Logging only a prefix is a behavior change worth calling out.")

# A shell sweep for the stragglers: these writes are only guessed from the commands.
say("A few generated files and scripts still mention logx. I'll fix those with sed and regenerate the docs.")
bash("sed -i 's#internal/logx#internal/obs#g' internal/api/openapi.gen.go internal/store/queries.gen.go", took=0.3)
bash("sed -i 's/LOG_FORMAT=text/LOG_FORMAT=json/' deploy/harbor.env scripts/dev.sh", took=0.2)
bash("go run ./cmd/harbor docs > docs/logging.md", took=4.0)
bash("git diff --stat | tee /tmp/harbor-slog.stat", " 58 files changed, 412 insertions(+), 377 deletions(-)", took=0.5)

edit("internal/obs/log.go", "func FromContext(ctx context.Context) *slog.Logger {",
     "// The returned logger is never nil.\nfunc FromContext(ctx context.Context) *slog.Logger {", 11)
edit("internal/obs/log_test.go", "func TestFromContextDefault(t *testing.T) {",
     "func TestWithRoundTrip(t *testing.T) {\n\tl := slog.New(slog.DiscardHandler)\n\tif FromContext(With(context.Background(), l)) != l {\n"
     "\t\tt.Fatal(\"lost logger\")\n\t}\n}\n\nfunc TestFromContextDefault(t *testing.T) {", 9)
write("docs/adr/0007-structured-logging.md", "# 7. Structured logging with log/slog\n\nHarbor logs JSON through log/slog.\n"
      "Fields are snake_case. Request handlers get their logger from obs.FromContext.\n")
edit("README.md", "Logs are plain text by default.", "Logs are JSON lines. Set LOG_LEVEL to debug, info, warn, or error.", 52)
edit("internal/config/config.go", "func (c Config) LogLevel() logx.Level {\n\treturn logx.ParseLevel(c.Level)\n}\n", "", 55)

bash("grep -rn 'internal/logx' --include=*.go . | grep -v '^./internal/logx/'", "", took=0.8)
say("Nothing imports logx any more. Removing the package.")
bash("git rm -r -q internal/logx", took=0.4)
bash("go build ./... && go vet ./...", took=9.0)
bash("go test ./... -count=1", "FAIL\tgithub.com/dev/harbor/internal/api [build failed]\n"
     "internal/api/uploads_test.go:14:2: \"io\" imported and not used", error=True, took=34.0)
edit("internal/api/uploads_test.go", "\t\"io\"\n", "", 6)
bash("go test ./... -count=1", "ok  \tgithub.com/dev/harbor/cmd/harbor\t0.031s\nok  \tgithub.com/dev/harbor/internal/api\t1.904s\n"
     "ok  \tgithub.com/dev/harbor/internal/store\t3.208s\nok  \tgithub.com/dev/harbor/internal/queue/workers\t2.114s", took=38.0)

user("Looks good. Can you add a test that request_id shows up on handler logs?")
think("Capture output with a JSON handler on a buffer, call a handler through the middleware, decode the line.")
write("internal/api/middleware_test.go", "package api\n\nimport (\n\t\"bytes\"\n\t\"encoding/json\"\n\t\"log/slog\"\n"
      "\t\"net/http/httptest\"\n\t\"testing\"\n)\n\nfunc TestRequestIDLogged(t *testing.T) {\n\tvar buf bytes.Buffer\n"
      "\tslog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))\n\th := requestLogger(health{})\n"
      "\th.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(\"GET\", \"/health\", nil))\n"
      "\tvar line map[string]any\n\tif err := json.Unmarshal(buf.Bytes(), &line); err != nil {\n\t\tt.Fatal(err)\n\t}\n"
      "\tif line[\"request_id\"] == nil {\n\t\tt.Fatalf(\"no request_id in %s\", buf.String())\n\t}\n}\n")
bash("go test ./internal/api/ -run RequestID -count=1", "--- FAIL: TestRequestIDLogged (0.00s)\n    middleware_test.go:22: no request_id in ",
     error=True, took=6.0)
think("Health does not log anything, so the buffer is empty. Log one line at the end of the middleware instead.")
edit("internal/api/middleware.go", "\tnext.ServeHTTP(w, r.WithContext(ctx))",
     "\tnext.ServeHTTP(w, r.WithContext(ctx))\n\tlog.Info(\"request\", slog.String(\"method\", r.Method), slog.String(\"path\", r.URL.Path))", 40)
edit("internal/api/health.go", "\tobs.FromContext(r.Context()).Debug(\"health\")", "", 18)
bash("go test ./internal/api/ -run RequestID -count=1", "ok  \tgithub.com/dev/harbor/internal/api\t0.011s", took=6.0)
edit("internal/api/middleware_test.go", "\tslog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))",
     "\tprev := slog.Default()\n\tt.Cleanup(func() { slog.SetDefault(prev) })\n\tslog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))", 13)
edit("internal/api/middleware.go", "\tlog.Info(\"request\",", "\tlog.Info(\"request done\",", 41)
bash("go test ./... -count=1", "ok  \tgithub.com/dev/harbor/cmd/harbor\t0.030s\nok  \tgithub.com/dev/harbor/internal/api\t1.877s\n"
     "ok  \tgithub.com/dev/harbor/internal/obs\t0.008s", took=36.0)
edit("CHANGELOG.md", "## Unreleased\n", "## Unreleased\n\n- Logs are JSON through log/slog with snake_case fields.\n"
     "- Auth logs only a token prefix on issue.\n", 1)
say("Done. Every package logs through log/slog with snake_case fields, request_id rides along from the middleware, "
    "logx is deleted, and go test ./... passes. One behavior change: auth now logs a token prefix instead of the full token.",
    pause=6)

out = Path(__file__).resolve().parent.parent / "testdata" / "trace-long.jsonl"
with out.open("w") as f:
    for line in records:
        f.write(json.dumps(line, ensure_ascii=False, separators=(",", ":")) + "\n")
print(f"{out}: {len(records)} records, {(clock - START).total_seconds() / 60:.1f} minutes")
