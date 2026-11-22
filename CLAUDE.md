# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Repository Overview

**schedule** is a Go job scheduler that runs SKELTON's batch jobs at set times, in place of
Windows Task Scheduler. It runs as a long-running process (as `SKELTON\Administrator`).

**Module**: `github.com/pootwaddle/schedule`
**Type**: Executable (service)

Since 2026-11-22 the jobs live in **`C:\AUTOJOB\schedule.yaml`** (autojob repo), not in
the code, and schedule.exe rereads that file at each heartbeat. Adding, moving or
disabling a job is a yaml edit: no compile, no restart. The job list and times are
documented in the yaml itself; don't duplicate them here.

## Dependencies

- `github.com/go-co-op/gocron/v2`: scheduling. Replaced carlescere/scheduler (unmaintained since 2017, no monthly jobs). Pinned in go.mod; its releases are frequent, so read the changelog before bumping.
- `go.yaml.in/yaml/v4`: schedule.yaml, strict (`WithKnownFields`), same as retention and backup.
- `github.com/pootwaddle/slogger`: logging.

## Usage

```powershell
schedule.exe                                   # runs C:\AUTOJOB\schedule.yaml
schedule.exe -config <path>                    # another yaml
schedule.exe -check -config C:\AUTOJOB\schedule.yaml   # validate, list next runs, exit
```

`-check` gives each job a no-op task, so nothing runs. Use it after any yaml edit.

## Architecture

- `config.go`: `Config`/`JobConfig`, `loadConfig`/`validate` (unknown keys, unique names, exactly one of `daily`/`weekly`/`monthly`/`every`/`cron`, parseable times, `every` and `heartbeat` at least 1m, the .bat exists), `Check.validate` (the `check:` block), `definition()` (yaml → gocron `JobDefinition`), and `tryDefinitions`, which adds every job to a never-started scheduler so gocron's own checks (cron specs) also run at load time. Disabled jobs are validated too.
- `runner.go`: `runBat`, the one job body: log "Running job", `CMD /C <bat>`, log "Job failed" on error. `log_output: true` (backup) uses CombinedOutput and logs it, truncated, on failure.
- `reload.go`: `jobSet` (gocron job IDs by name), `addAll` at startup, `reloadIfChanged` (called by Heartbeat), and `diffJobs`, a pure function that's unit-tested.
- `schedule.go`: flags, startup, the two built-in jobs (RotateLog 00:02:01; Heartbeat every `heartbeat`, default 30m), `runCheck`.

### Behavior worth knowing

- **No overlapping runs**: every job uses `WithSingletonMode(LimitModeReschedule)`, so a run that's due while the same job is still running is skipped (the old library did the same).
- **`every:` jobs also run at startup** (`WithStartImmediately`), as they did under carlescere, but not when a reload adds them.
- **Reload** (each heartbeat): if the yaml's modification time changed, load and validate it. An invalid file logs an ERROR once per save and the running schedule stays. A valid one is compared by job name with what's scheduled: new → `NewJob`, gone or newly disabled → `RemoveJob`, any field changed → `Update`, unchanged → untouched (interval timers keep their phase). It logs one line per change and `Reloaded schedule.yaml: +A -R ~C (F failed)`.
- `RemoveJob`/`Update` don't stop a .bat that's already running; the tasks use plain `exec.Command`, not a context.
- `heartbeat:` is read at startup only; a reload that changes it logs a warning.
- A bad yaml at startup exits 1: no schedule is safer than a wrong one.
- Times are local (`WithLocation(time.Local)`); gocron's default DST policy applies.

## Build, test, deploy

```powershell
go test
go build
```

- Deploy with `C:\AUTOJOB\exe.bat`. Stop schedule.exe on SKELTON first; start it again afterwards.
- `schedule.yaml` deploys like any autojob file: edit in the autojob repo, copy to `\\skelton\c\AUTOJOB\`, commit. Or edit it on SKELTON, which the automation backup copies back.
- A job's `check:` block (zip glob, `mai`, `done` program, `done_per_run`, `min`) is for
  jobcheck, which reads schedule.yaml directly. schedule.exe only validates it, and
  `diffJobs` ignores it, so editing a check never reschedules the job.
