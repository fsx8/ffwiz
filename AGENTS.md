# ffwiz Project Context

## Project Overview

**ffwiz** (ffmpeg wizard) is a terminal UI (TUI) built on top of FFmpeg. It provides an intuitive, menu-driven interface for common audio and video manipulation tasks without needing to memorize FFmpeg commands. ffwiz is a standalone Go project (it originated as a fork of a Python tool; the history was restarted and the fork network left — MIT `LICENSE` intentionally retains the original copyright notice).

### Key Features

- **Inspect Media Properties**: Detailed information about video, audio, subtitle, attachment, and data streams, plus format/stream tags (sanitized), display rotation vs coded dimensions, SAR/DAR, HDR10 mastering-display/CLL side data, and chapter list (`ffprobe -show_chapters` inside the single probe call)
- **Join Videos**: Concatenate multiple videos with automatic resolution and sample rate handling — targets come from the first input's DISPLAY geometry (rotation + SAR aware, `ffprobe.Stream.DisplayDims`), every input is normalized to square pixels (`setsar=1`) before the fit-scale/pad so anamorphic mixes cannot distort, the output is always `yuv420p`, and an HDR/10-bit source shows a crushing note on the confirm screen
- **Trim Videos**: Lossless cutting (`-c copy` + `-map 0 -dn` so every audio/video/subtitle/attachment stream survives — data streams are excluded because most muxers reject them — output-side `-ss`/`-to` for ffmpeg 4.x compat, keyframe snapping via `SnapToKeyframe`) plus a **Frame-accurate (re-encode)** mode toggle (`BuildAccurateTrimCmd`, output-side `-ss`/`-to` with CRF 18 re-encode, `StreamLayout` preservation, and HDR 10-bit branch)
- **Extract Audio**: Multi-track audio picker (skipped automatically for single-track files) with re-encode to mp3/flac/wav (preserving >16-bit/float WAV depth) plus **lossless stream-copy** (`-c:a copy` mapped to native extensions: aac/alac→`.m4a`, mp3→`.mp3`, opus→`.opus`, vorbis→`.ogg`, flac→`.flac`, ac3→`.ac3`, eac3→`.eac3`, dts/truehd/pcm→`.mka`, refusing incompatible output extensions explicitly)
- **Interactive Conversion**: Granular per-track control (keep/remove/convert with codec selection); Modify Tracks takes `a` to import external subtitle/audio files as new output tracks — after probing, prompts for ISO-639-2 language (prefilled from source or `und`), optional title, default-subtitle toggle, and `-sub_charenc` when a `.srt` contains non-UTF-8 bytes, emitting deterministic per-stream `-metadata:s:<type>:<outIndex>` and `-disposition:<type>:<outIndex> default` flags; each source file becomes its own `-i` input and the added streams run through the same container normalization as the originals
- **Batch Conversion**: Convert a whole directory with quality presets (incl. 2-step GIF palette); the copy preset maps every stream and normalizes per target container through the same `NormalizeCodecForContainer` rules as Modify Tracks (mkv copies every non-data stream via enumerated maps; mp4/mov re-encode unmuxable audio — vorbis/flac/opus/dts/truehd/most pcm — to AAC and text subs to mov_text while dropping bitmap subs, and adapt legacy video codecs the muxer rejects; avi/webm fall back to a re-encode). Per-file probes are timeout-bounded, HDR/10-bit re-encodes are counted and reported as an 8-bit SDR note, `_batch` outputs are skipped across formats, and quitting mid-run waits for the in-flight ffmpeg to die
- **Video Editing**: resize (presets/custom, `-2` auto dimension; presets scale the SHORT side so portrait video is not shrunk, custom dims are even-rounded), crop, rotate/flip (transform.go), compress (quality levels, HEVC by default, plus an optional audio conversion, edited through the shared **encoder settings panel**; **2-pass ABR target-size (MB)** mode, software only, with private temp passlog cleanup and audio-only bitrate targeting), speed (setpts + per-track atempo chain, 0.25–4x), reverse, lossless mute, **single-pass loudness normalization** (`loudnorm`, -16/-14/-23 LUFS presets, per-track audio chains, video/subs copied, audio-only supported) (effects.go), and **burn-in subtitles** (embedded text tracks via `:si=` or external `.srt`/`.ass`/`.ssa`/`.vtt` sidecars with two-level ffmpeg filtergraph path escaping, dropping soft subtitle tracks) — speed/reverse process every probed audio track, not just the first; reverse aligns audio to the video length before reversing (trim + pad), and speed ≠ 1x / reverse drop stale chapter marks; compress/resize/transform/accurate-trim/burn-subs map the probed video stream and preserve every audio and container-compatible subtitle track explicitly (`ffmpeg.StreamLayout` + `NormalizeCodecForContainer`), and every HEVC-producing generator tags MP4-family outputs `hvc1`; crop/resizing wizards reason in displayed (rotation-aware) dimensions; Modify Tracks takes bulk Shift+K/R/C (keep/remove all, convert every kept track of the cursor type via one codec prompt) and shows track titles, truncated so each track stays one line
- **HDR preservation**: the re-encode features (compress incl. 2-pass target-size, resize, transform, speed/reverse, accurate trim, burn-in subtitles, Modify Tracks convert to libx265) keep HDR/10-bit sources intact — 10-bit HEVC (`libx265`) with the source's color signaling re-asserted by a `setparams` filter segment (portable: the `-color_*` output flags no longer reach the muxer on ffmpeg 7.1+/8.x, filter side data does on every version) plus `format=yuv420p10le`, and probed mastering-display/CLL side data forwarded to `-x265-params hdr10=1:master-display=...:max-cll=...` when ffprobe surfaces it (omitted gracefully otherwise; the side-data JSON is accepted under both `stream_side_data_list` and `side_data_list` key spellings). Detection (`pixDepth > 8` or an HDR transfer) lives in `internal/ffmpeg/hdr.go` so generators and UI agree; the wizards show an informational note instead of the old crushing warning, and MP4-family HEVC outputs carry the Apple `hvc1` tag. Batch presets keep HDR/10-bit per file when the chosen encoder can write it (the default HEVC can) and count the files that end up 8-bit; Join always outputs 8-bit and keeps the warning
- **Screenshots**: single-frame grab at a timestamp (input-side `-ss`, png/jpg)
- **Metadata Editor**: lossless tag edit (`-metadata`, keys sorted for determinism) and full strip (`-map_metadata -1 -map_chapters -1` plus per-stream tag clears; `-map 0` is required so ffmpeg's auto-selection does not drop "non-best" streams)
- **Copy-Command & Headless `--print` Mode**: `execx.Cmd.String()` shell-quotes arguments safely for copy-paste; exec screens (`y`/`c`) and confirm screens (`c`) copy the exact ffmpeg command to the clipboard (falling back to `ffmpeg_log.txt` in headless environments). `ffwiz --print <action> [flags] <file>` runs probe + deterministic generator headlessly without starting the TUI and prints the shell-escaped command(s) (supports `compress`, `trim`, `extract-audio`, `resize`, `rotate`, `flip`, `crop`, `speed`, `reverse`, `mute`, `loudnorm`, `screenshot`, `burn-subs`; interactive-only `tracks`, `batch`, `metadata`, `join` are documented as unsupported)
- **Live Progress Bar**: ffmpeg runs with `-nostats -progress pipe:1`; stdout lines are parsed (`internal/ffmpeg/progress.go`) against ffprobe-derived total duration and rendered as a percent bar with ETA — wizards that know the output length better than flag parsing (trim cuts, target-size 2-pass, screenshot grabs, side-input converts) pin an explicit expected total instead
- **Background Runs**: explicit opt-in on every screen that starts ffmpeg (`b`, or `Ctrl+G` while a file name field has focus; not `Ctrl+B`, tmux's prefix). `ffwiz status [id] [--watch] [--json]`, `cancel <id>`, `logs <id>`, plus the **Background Jobs** screen (live log, cancel, retry, start now, queue limit, completion line on/off). When a job ends, one line is printed to the user's terminal. See "Background jobs" below

### Architecture

- `cmd/ffwiz/`: Application entrypoint (flag parsing, `-version`, `-path`, `--print`, `status`/`cancel`/`logs`/`__worker` subcommands, SIGHUP/SIGTERM/SIGINT teardown, Docker PID 1 wait/reap)
- `internal/app/`: Bubble Tea screens and navigation (stack-based: menus + wizards + exec view + Background Jobs screen)
- `internal/jobs/`: UI-free job runner (`RunSteps`, `RunBatch` shared by foreground screens and background workers), versioned plan/state storage (`0700` per-job dirs under `$XDG_STATE_HOME/ffwiz` / platform equivalent), OS file locks (`flock`/`LockFileEx`), lock-based queue, detached worker launcher, completion-line TTY delivery, output reservations of foreground runs, crash sweep (`interrupted`), and logind check
- `internal/ffmpeg/`: Deterministic FFmpeg argument generation (one file per feature, no subprocesses here)
- `internal/ffprobe/`: ffprobe JSON parsing and probing
- Encoder settings: `ffmpeg/encoders.go` (the table of video encoders and `VideoSettings` -> args) and `ffmpeg/audioenc.go` (`AudioSettings`) are the single source for encode flags in Modify Tracks and Compress; `app/capabilities.go` verifies hardware encoders with trial encodes and explains failures; `app/encoder_panel.go` is the shared settings UI. `app/encode_rows.go` is the "Video:/Audio:" rows every other re-encoding screen shows (default codec rule in `defaultCodec`); their generators take the choice as a trailing `ffmpeg.Reencode`, and a plain `ColorProps` there keeps the historical software command (used by `--print`)
- `internal/execx/`: Process execution (buffered + streaming stdout/stderr with per-line callbacks, context-aware cancellation)
- `internal/media/`: Media file discovery helpers

### Technologies

- Go (see `go.mod` for the exact minimum version)
- FFmpeg/ffprobe as external runtime dependencies (not bundled)
- bubbletea, bubbles, lipgloss ( Charm )

## Building and Running

### Prerequisites

- Go toolchain (version per `go.mod`)
- FFmpeg + ffprobe in PATH (ffprobe ships with ffmpeg)

### From Source

```bash
git clone https://github.com/fsx8/ffwiz.git
cd ffwiz
go run ./cmd/ffwiz            # or: go build ./cmd/ffwiz
```

- Optional arg: `ffwiz [file_or_folder]` opens the action menu / join wizard directly
- `-version` prints the version (goreleaser ldflags, or module build info via `go install`)

## Development Conventions

### Git

- **Default branch: `main`** — the only development branch
- **`gh-pages` is auto-generated** (hosts the apt repository); never edit manually
- Commit identity must be `fsx8 <fsx8@users.noreply.github.com>` (already set in this repo's local git config — do not override with a global/other identity)
- History was deliberately restarted (single root commit); do not re-introduce old refs

### Code Style

- Core FFmpeg argument generation lives in `internal/ffmpeg/` and must stay deterministic (pure functions -> `Cmd{Args}`)
- UI flows live in `internal/app/` on Bubble Tea components; navigation via `push`/`pop`/`replace` cmds in `nav.go`
- All subprocess execution goes through `internal/execx` and must respect context cancellation (Ctrl+C/Esc/SIGHUP/SIGTERM on normal foreground runs must never orphan a running ffmpeg, ffprobe, or encoder-detection child — explicit background runs are the sole exception and belong to their worker process)

### Error Handling

- Errors are logged to `ffmpeg_log.txt` in the working directory
- Ctrl+C, SIGHUP, and SIGTERM cancel in-flight foreground ffmpeg/ffprobe children; screens show streamed stderr in a viewport. Quitting while a command runs is structural: the screen's cancel command (and main's `execx.InFlight` wait) blocks until the process group is dead and partial outputs/temp files are removed before the program exits, and `execx.RunStreaming` drains pipes through exec-managed copiers so a grandchild holding them can only delay return by `execx`'s WaitDelay, never hang it
- Progress flags are added at execution sites via `ffmpeg.AddProgressArgs`, never inside the deterministic generators themselves

### Testing

Two-tier contract: unit tests assert on generated arguments and model state without executing anything; integration tests run real ffmpeg, then ffprobe the written output files and assert stream layout (codecs, counts, channels, durations, pix_fmt, tags) — a feature claim is only trusted when proven by the integration tier.

- `go test ./...` — deterministic command/argument generation tests; no FFmpeg execution
- `go test -tags=integration ./...` — end-to-end tests that run real ffmpeg/ffprobe through every feature (trim, join, track editing, batch/GIF, progress parsing) plus a remux scenario matrix over `hdr4k.mkv` (remove/convert audio, keep/remove subtitles, metadata/tag preservation, mkv→mp4/webm container adaptation); they self-skip when tools or fixtures are missing
- `scripts/testmedia.sh` — regenerates the deterministic fixture set into `testmedia/` (gitignored; lavfi sources, ~25s to build). Includes `hdr4k.mkv`: 4K HEVC 10-bit HDR10 with DTS 5.1 + EAC3 5.1 + AAC and 4 subtitle tracks, plus `hdr_small.mkv`: 480x270 HEVC 10-bit HDR10 + stereo AAC for the fast HDR re-encode tests (both lay the HDR signaling in via the `setparams` filter, never the `-color_*` flags). Note: ffmpeg can only ENCODE DTS core (`-strict -2`, experimental encoder) — DTS-HD MA is decode-only upstream; a true HD-MA sample would have to be supplied manually
- CI: `.github/workflows/tests.yml` runs both tiers on Linux on every push/PR (installs ffmpeg + generates fixtures; FFmpeg 4.4, the distro version and 8); Windows and macOS jobs run the unit tests and the detach test. macOS runners are sometimes unavailable, which shows as a cancelled job after 15 minutes
- Automated PR review: CodeRabbit + Greptile (GitHub Apps, free OSS tiers) and Codex review every PR — config lives in `.coderabbit.yaml` (quiet profile; path instructions mirror the invariants above). Until the repo reaches 10 stars, CodeRabbit must be triggered manually per PR with `@coderabbitai review`
- Before handing back work: `gofmt -l .`, `go vet ./...`, `go build ./...`, `go test ./...`

### Background jobs

- One detached `ffwiz __worker --job <id>` per job, no daemon. Liveness is the held `worker.lock`, never a PID. `IsLocked` probes with a shared lock and owners use `tryLockWait`, because a probe can briefly be in the way. Read liveness before state (`GetJob`): only a dead worker's state is final
- `internal/jobs` holds the only run logic (`RunSteps`, `RunBatch`); the foreground screens call it too. Workers write to `.ffwiz-tmp-<id>-<random>-<hash><ext>` next to the output, flush, then rename, so an existing file survives failure, cancel and crash. A plan must be plain data: anything a retry needs to recreate goes into `TempPaths`/`TempFiles`
- Workers do no encoder detection. Batch therefore stores two encoder choices, for 8-bit and for HDR/10-bit files
- Use a new session (`setsid`), not `systemd-run --user`: without lingering the latter dies at logout (verified on Ubuntu 24.04)
- Completion line: the terminal the job came from, else the user's most recently used one, else the next ffwiz start. A terminal the user does not own is skipped; Tailscale SSH gives ownership only to login shells, not to `ssh host command`. A running TUI holds a lock for its terminal and shows the notice itself
- Hard-killed worker: ffmpeg dies with it on Linux (`Pdeathsig`) and Windows (the worker puts itself in a kill-on-close job object). macOS has neither, so the next start stops it after checking its start time
- `StartJob` checks for an output conflict and starts the worker under one lock (`submit.lock`), because only live jobs count as a conflict; the checks in the screens are just early feedback. Foreground runs register their output the same way (`ReserveForeground`, held until the partial output is cleaned up)
- The state directory holds commands we run, so `OpenAt` refuses one that others own or can write to. Paths are made absolute, since workers change directory
- Foreground shutdown waits for every child, probes included: `main` hands out an `execx.Tracked` runner. Do not create another runner for the TUI
- Docker: as the container's main process ffwiz stays until the jobs end, and stops them cleanly on `docker stop`. State is in `/tmp`, because HOME is the user's mounted folder
- Windows and macOS are covered by CI's detach test only (cancel, hard-killed worker, double submission, with a stand-in for ffmpeg); surviving a Windows SSH logout and the Windows completion line are unverified

### Hardware encoding

- Quality levels (High…Extreme) are per-encoder numbers in `ffmpeg/encoders.go`; the same number is not the same quality on another encoder. libx265, libsvtav1, VAAPI and QSV were matched to libx264 by VMAF (2026-12, 1080p SDR film clips, Intel N150); VideoToolbox was matched the same way on two of those clips (Apple Silicon, 2026-12); libaom, VP9, VP8 and NVENC (incl. AV1) are unmeasured estimates
- Commands with CPU filters decode with `-hwaccel vaapi` and upload after filtering; commands without them (Compress, Modify Tracks, accurate trim, Batch) keep frames on the GPU. Join only encodes there
- NVENC follows the same two shapes with `-hwaccel cuda` and `format=…|cuda,hwupload,scale_cuda`. A command whose frames stay on the GPU must not pass `-pix_fmt`
- Detection runs a trial encode with the real options (`TrialEncodeArgs`). For NVENC a second trial (`TrialGPUFrameArgs`) runs the GPU-frame filter chain; where it fails, `VideoSettings.NoGPUFrames` routes frames through system memory instead. Apply `encoderCaps.adapt` to any settings before building a command
- VAAPI `compression_level` is a speed setting on Intel only (Mesa reads it as bit flags), so detection sets `VideoSettings.SpeedDial` from the render node's vendor id; `hevc_vaapi` defaults to the fastest level there and `hevc_qsv` to preset `veryfast` (same VMAF, 30-60% faster on an N150); the H.264 encoders lose about a VMAF point when hurried, so their defaults are the slower ones
- VAAPI decodes on the GPU as well, with a filter chain (`format=…|vaapi,hwupload,scale_vaapi`) that also accepts CPU-decoded frames, so unsupported sources still encode
- CI has no GPU. The `Detected` integration tests run every encoder that passes detection, so run them on real hardware after touching encoder arguments. NVENC has not been verified on hardware; VideoToolbox was verified on an Apple Silicon Mac
- FFmpeg builds differ: Homebrew's `ffmpeg` has no libass (no `subtitles` filter) and no libvorbis. Burn-in checks `hasFilter` and audio choices follow detection (`offersAudio`); burn-in integration tests call `requireSubtitlesFilter`
- Three Docker variants, all non-root: default (`Dockerfile`, Intel VAAPI/QSV drivers on x86_64), `-amd` (same file plus Mesa via `EXTRA_PACKAGES`), `-nvidia` (`Dockerfile.nvidia`, Debian because the NVIDIA toolkit mounts glibc libraries; its ffmpeg sets the minimum driver version quoted in the README). VAAPI users pass `--device /dev/dri` and `--group-add <render gid>`, NVIDIA users `--gpus all`

## Release & Distribution

Releasing = push a `v*` tag on `main`. goreleaser (`.goreleaser.yaml`) then builds everything; downstream workflows pick up the rest automatically.

| Channel | Mechanism |
|---|---|
| Binaries / `.deb` / `.rpm` | goreleaser -> GitHub Release assets (11 files) |
| Homebrew (macOS) | goreleaser `homebrew_casks` -> `fsx8/homebrew-tap` (needs `HOMEBREW_TAP_TOKEN` secret) |
| Docker | goreleaser `dockers_v2` -> `ghcr.io/fsx8/ffwiz`, tags `latest`, `latest-amd`, `latest-nvidia` (and versioned), ffmpeg bundled |
| apt (Ubuntu/Debian servers) | `apt.yml` workflow auto-runs on Release completion (`workflow_run` trigger — `on: release` does NOT fire because goreleaser publishes with `GITHUB_TOKEN`), signs and pushes the repo to `gh-pages` (needs `APT_GPG_PRIVATE_KEY` secret) |
| npm | `npm.yml` auto-runs on Release completion (`workflow_run` — prereleases are skipped so `latest` never points at one); `workflow_dispatch` kept for retries (never re-publishes an existing version — registry is immutable). Uses OIDC **trusted publishing** (no npm token); stages README+LICENSE into `npm/` and rewrites relative links; registered publisher: fsx8/ffwiz, workflow `npm.yml` |
| go install | works automatically via the module path `github.com/fsx8/ffwiz/cmd/ffwiz` |

One-line installer (served from Pages): `curl -fsSL https://fsx8.github.io/ffwiz/install.sh | sudo bash` — source in `scripts/install.sh`, re-copied to `gh-pages` by `apt.yml` on each release.

Version injection: goreleaser sets `main.version` via ldflags; `go install` builds fall back to module build info (see `effectiveVersion()` in `cmd/ffwiz/main.go`).

## Key Files and Directories

- `go.mod` / `go.sum`: module `github.com/fsx8/ffwiz` and dependencies
- `.goreleaser.yaml`: builds, archives, nfpms, homebrew cask, docker
- `.github/workflows/`: `release.yml` (goreleaser), `apt.yml` (apt repo), `npm.yml` (npm publish), `tests.yml` (CI)
- `scripts/install.sh`: apt one-line installer
- `npm/`: npm wrapper package (binary-downloading launcher)
- `Dockerfile`, `Dockerfile.nvidia`: container images (used by goreleaser with prebuilt binaries)
- `gh-pages` branch: published apt repository (`apt/`, `KEY.gpg`, `install.sh`) — generated

## Important Notes

1. FFmpeg must be installed separately on the user's system (except in the Docker image, which bundles it)
2. The app creates `ffmpeg_log.txt` in the working directory each session
3. Trim uses output-side seeking deliberately — do not move `-ss`/`-to` before `-i` (breaks ffmpeg 4.x, e.g. Ubuntu 22.04). Because `-c copy` can only start a video at a keyframe, the trim wizard probes keyframes (`ffprobe -skip_frame nokey`, `ffprobe.Prober.Keyframes` — already shifted by the container start_time so the values are file-relative, matching what output-side `-ss` means to ffmpeg) and snaps the requested start to the previous keyframe (`ffmpeg.SnapToKeyframe`, ~50 ms tolerance); a mid-GOP cut therefore begins up to one GOP earlier than requested instead of dropping video packets — without keyframe data the trim runs unsnapped (graceful fallback). Pinned by `TestTrimMidGOPSnapsToPreviousKeyframe` and the start-time offset test in `internal/integration/trim_offset_test.go`
4. Registry immutability: fixing a broken npm package or README requires a new version tag, never a force-publish
