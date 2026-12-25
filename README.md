# 🎬 ffwiz

<p align="center">
    <a href="https://github.com/fsx8/ffwiz/releases">
        <img src="https://img.shields.io/github/v/release/fsx8/ffwiz?label=release" alt="GitHub Release">
    </a>
    <a href="https://github.com/fsx8/ffwiz/pkgs/container/ffwiz">
        <img src="https://img.shields.io/badge/docker-ghcr.io%2Ffsx8%2Fffwiz-2496ed?logo=docker&logoColor=white" alt="Docker image">
    </a>
    <a href="https://www.npmjs.com/package/ffwiz">
        <img src="https://img.shields.io/npm/v/ffwiz?label=npm&color=cb3837" alt="npm version">
    </a>
    <br>
    <a href="https://github.com/fsx8/ffwiz#2-debianubuntu--apt-repository-recommended-for-servers">
        <img src="https://img.shields.io/badge/apt-repository-0067a5?logo=debian&logoColor=white" alt="apt repository">
    </a>
    <a href="https://github.com/fsx8/homebrew-tap">
        <img src="https://img.shields.io/badge/homebrew-fsx8%2Ftap%2Fffwiz-orange?logo=homebrew&logoColor=white" alt="Homebrew tap">
    </a>
    <a href="https://pkg.go.dev/github.com/fsx8/ffwiz/cmd/ffwiz">
        <img src="https://img.shields.io/badge/go-install-00ADD8?logo=go&logoColor=white" alt="go install">
    </a>
    <a href="https://pkg.go.dev/github.com/fsx8/ffwiz">
        <img src="https://pkg.go.dev/badge/github.com/fsx8/ffwiz.svg" alt="Go Reference">
    </a>
</p>

> Your Video editor within CLI 🚀

A powerful and user-friendly TUI (Bubble Tea) for converting, manipulating, and inspecting media files using the power of FFmpeg. It provides a simple menu-driven interface to perform common audio and video tasks without needing to memorize complex FFmpeg commands.

## 📺 Demo

![ffwiz screencast](docs/demo.gif)

## ✨ Features

- **Inspect Media Properties**: View detailed information about video and audio streams, including codecs, resolution, frame rate, bitrates, and more.
- **Convert & Transcode**: Convert videos and audio to a wide range of popular formats (MP4, MKV, WebM, MP3, FLAC, WAV, GIF) with simple quality presets.
- **Video Editing**: Resize (2160p/1080p/720p/480p presets or custom, aspect-preserving), crop, rotate (90°/180°/270°) and flip, compress with quality presets on a hardware or software encoder, change speed (0.25x–4x, audio pitch-corrected), reverse, losslessly mute, normalize loudness, and burn in subtitles — every operation with a live progress bar.
- **Join Videos (Concatenate)**: Combine two or more videos into a single file. The tool automatically handles differences in resolution and audio sample rates for a seamless join.
- **Trim (Cut) Videos**: Easily cut a video to a specific start and end time without re-encoding for fast, lossless clips, or re-encode for a frame-accurate cut.
- **Interactive Track Editing**: Keep/remove/convert individual video/audio/subtitle tracks and generate an FFmpeg command deterministically.
- **Screenshots**: Grab a single frame as PNG or JPG at any timestamp.
- **Metadata Editor**: Edit title/artist/comment tags or strip all metadata (including per-stream language/title tags) via lossless remux.
- **Live Progress**: Every operation streams FFmpeg's machine-readable progress into a terminal progress bar with percentage, processed/total time, ETA and encode speed — plus streamed stderr for diagnosis.
- **Background Runs**: Start a long encode in the background and close ffwiz or your SSH session. `ffwiz status` shows progress, speed and ETA, and a line in your terminal tells you when it is done. See [Background runs](#-background-runs).
- **TUI Interface**: A modern, keyboard-friendly terminal UI built with Bubble Tea.

## 📦 Installation

<details>
<summary><b>Prerequisite: Install FFmpeg</b></summary>

> [!NOTE]
> `ffwiz` shells out to the `ffmpeg` and `ffprobe` executables. It does not bundle FFmpeg. Therefore, you must have FFmpeg installed on your system and available in your terminal's PATH.
>
> **FFmpeg 4.x is the minimum supported version**; newer major versions (5.x through 9.x) work equally well. Commands are generated to stay compatible with older builds (e.g. lossless trimming uses output-side seeking, which FFmpeg 4.x requires) and avoid options removed in recent releases.

For **macOS** users, the easiest way to install it is with [Homebrew](https://brew.sh/):

```bash
brew install ffmpeg
```

For **Windows** users, you can use a package manager like [Chocolatey](https://chocolatey.org/) or [Scoop](https://scoop.sh/):

```bash
# Using Chocolatey
choco install ffmpeg

# Using Scoop
scoop install ffmpeg
```

For **Linux** users, use your distribution's package manager:

```bash
# Debian/Ubuntu
sudo apt install ffmpeg

# Fedora
sudo dnf install ffmpeg

# Arch
sudo pacman -S ffmpeg
```

More options, static builds, and other distributions: **[ffmpeg.org/download.html](https://ffmpeg.org/download.html)**

The only exception is the Docker image below, which ships with ffmpeg bundled.

</details>

### 1. Homebrew (macOS)

```bash
brew install fsx8/tap/ffwiz
```

### 2. Debian/Ubuntu — APT repository (recommended for servers)

One command — adds the signed repository and installs (or upgrades) `ffwiz`:

```bash
curl -fsSL https://fsx8.github.io/ffwiz/install.sh | sudo bash
```

Works on any apt-based system (Ubuntu, Debian, derivatives) on `amd64` or `arm64`. The repository is GPG-signed and auto-published on every GitHub Release by `.github/workflows/apt.yml`, so `sudo apt upgrade` picks up new versions.

<details>
<summary>Manual setup (what the script does)</summary>

```bash
curl -fsSL https://fsx8.github.io/ffwiz/KEY.gpg | sudo gpg --dearmor -o /usr/share/keyrings/ffwiz-archive-keyring.gpg
echo "deb [signed-by=/usr/share/keyrings/ffwiz-archive-keyring.gpg] https://fsx8.github.io/ffwiz/apt stable main" | sudo tee /etc/apt/sources.list.d/ffwiz.list
sudo apt update && sudo apt install ffwiz
```

</details>

For a one-off install without adding the repo, you can also `apt install` a `.deb` directly (asset names use the plain architecture):

```bash
# Alternative: direct .deb install (no apt upgrade path)

# amd64
curl -LO https://github.com/fsx8/ffwiz/releases/latest/download/ffwiz_<version>_amd64.deb
sudo apt install ./ffwiz_<version>_amd64.deb

# arm64
curl -LO https://github.com/fsx8/ffwiz/releases/latest/download/ffwiz_<version>_arm64.deb
sudo apt install ./ffwiz_<version>_arm64.deb
```

### 3. Docker

```bash
docker run -it --rm -v "$PWD:/media" ghcr.io/fsx8/ffwiz

# Intel GPU (use the :latest-amd tag for AMD):
docker run -it --rm -v "$PWD:/media" --user "$(id -u):$(id -g)" --device /dev/dri \
  --group-add "$(stat -c %g /dev/dri/renderD128)" ghcr.io/fsx8/ffwiz

# NVIDIA GPU:
docker run -it --rm -v "$PWD:/media" --user "$(id -u):$(id -g)" --gpus all \
  ghcr.io/fsx8/ffwiz:latest-nvidia
```

Pick the image for your GPU, so that you only download the drivers you need:

| Tag | GPU | Platforms |
| --- | --- | --- |
| `latest` | Intel, or none | `linux/amd64`, `linux/arm64` (no GPU drivers on arm64) |
| `latest-amd` | AMD (includes the Intel drivers too) | `linux/amd64` |
| `latest-nvidia` | NVIDIA, with the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html) and driver 530.41.03 or newer | `linux/amd64` |

Every release also tags them by version (`vX.Y.Z`, `vX.Y.Z-amd`, `vX.Y.Z-nvidia`). FFmpeg is bundled, so the images also work as a base layer: `FROM ghcr.io/fsx8/ffwiz`.

### 4. npm

```bash
npm install -g ffwiz
```

A thin wrapper package that downloads the matching prebuilt binary from the release (needs `tar`, which ships with macOS, Linux, and Windows 10+). On npm 12+, install scripts are blocked by default, so the binary downloads on first run instead — or pass `--allow-scripts=ffwiz` to download during install (needed for offline use or read-only global directories):

```bash
npm install -g --allow-scripts=ffwiz ffwiz
```

### 5. go install

```bash
go install github.com/fsx8/ffwiz/cmd/ffwiz@latest
```

Requires a Go toolchain; the binary lands in `$(go env GOPATH)/bin` (make sure it's on your PATH). ffmpeg must still be installed separately.

> **Note:** building from source needs Go **1.25+** (see `go.mod`). Distro toolchains are often older (e.g. Ubuntu LTS); if `go install` fails there, use one of the prebuilt options above — the release binaries have no Go requirement.

### 6. Download from Release

If you prefer not to install a package, you can download a pre-built executable from the [Releases](https://github.com/fsx8/ffwiz/releases/latest) page.

1.  Download the executable for your operating system (Windows, macOS, or Linux).
2.  Place it in a directory with your media files.
3.  Run the executable directly from your terminal.

## 🚀 Usage

Launch the wizard from your terminal:

```bash
ffwiz                  # opens in the current directory
ffwiz video.mp4        # jump straight to the action menu for one file
ffwiz ~/Videos/        # open the join/batch wizards for a folder
ffwiz status           # list background jobs (supports [id], --watch, --json)
ffwiz cancel <id>      # cancel a running or queued background job
ffwiz logs <id>        # print the ffmpeg log for a background job
ffwiz --print compress video.mp4   # only print the ffmpeg command
```

> **Note:** Subcommand names (`status`, `cancel`, `logs`) take precedence over same-named files in the current directory. To open a file literally named `status`, pass `./status` or `-path status`.

A session walks through a handful of small screens:

1. **Main Menu** — process a single file, join multiple videos, batch-convert a directory, or manage background jobs.
2. **File Picker** — browse media files in the working directory or type any path; type-to-filter included.
3. **Action screen** — depending on your choice:
   - **Inspect** — full ffprobe summary: container, duration, overall bitrate, and one line per stream (codec, resolution, fps / sample rate, channels).
   - **Modify Tracks** — keep (`k`) / remove (`r`) / convert (`c`) each video/audio/subtitle track (bulk: `Shift+K`/`Shift+R` act on all tracks, `Shift+C` converts every track of the selected type with one codec pick), add external subtitle/audio files as new tracks with `a` (browse, pick, the imported entry shows as `NEW`; `r` on it removes it again), pick codecs (H.265, H.264, AV1, VP9, VP8 for video; AAC, E-AC-3, AC-3, Opus, MP3, Vorbis, FLAC for audio; SRT/ASS/mov_text for subtitles) and tune them under **Encoder settings** (see [Encoders and hardware acceleration](#-encoders-and-hardware-acceleration)), see stream titles in the list, and preview the exact generated FFmpeg command before anything runs.
   - **Trim** — lossless cut with `-c copy`; the start automatically snaps to the previous keyframe (probed via ffprobe), so mid-GOP cuts never drop or shorten the video track, and output-side seeking keeps older FFmpeg builds (e.g. 4.x) compatible. The frame-accurate mode re-encodes instead and starts exactly where you ask.
   - **Extract Audio** — rip an audio track losslessly (stream copy) or to MP3, FLAC or WAV; files without audio are detected up front.
   - **Resize** — 2160p/1080p/720p/480p presets or custom width/height; the free dimension auto-adjusts (even, aspect-preserving). Audio is copied.
   - **Rotate / Flip / Crop** — 90°/180°/270° rotation, horizontal/vertical mirror, or region cropping (fields pre-filled with a centered suggestion from the probe).
   - **Compress** — pick a quality (High…Extreme) or a target size in MB. The output step shows the video and audio settings it will use; change them there (engine, codec, quality, speed, audio conversion). Audio is copied unless you choose otherwise.
   - **Speed / Reverse / Mute / Loudness** — speed change 0.25x–4x (`setpts` + chained `atempo`, pitch-corrected audio), reverse playback, lossless mute (`-c copy -an`), or loudness normalization (-16, -14 or -23 LUFS).
   - **Take Screenshot** — grab a single frame at any timestamp as PNG or JPG.
   - **Edit Metadata** — edit title/artist/comment tags, or strip all metadata (global plus per-stream language/title) via lossless remux.
   - **Burn-in Subtitles** — draw an embedded text track or an external `.srt`/`.ass`/`.ssa`/`.vtt` file into the picture.
   - **Join** — multi-select videos with `Space` (selection order = playback order); targets are normalized automatically — scale/pad to the first input's geometry, resample audio — then concatenated, with a confirmation step previewing the whole command.
   - **Batch Convert** — convert every media file in a directory: MP4/MKV/MOV/AVI/WebM with High/Medium/Low presets on the encoder shown before the run (or stream-copy), audio-only targets, and high-quality palette-based GIFs; files without matching streams are skipped gracefully.
4. **Execution View** — live progress bar (`%`, processed/total, ETA, encode speed), streamed stderr for diagnosis, everything logged to `ffmpeg_log.txt`, and guaranteed no orphaned processes when you cancel (`Esc` / `Ctrl+C`).

The progress bar derives its total by probing the inputs up front (summing them for joins), so percentages are accurate rather than guessed. When a duration can't be determined it falls back to showing processed time with the spinner.

```text
Trimming video…

[███████████████░░░░░]  62%  01:14 / 02:00  ETA 00:38  2.4x
frame=18532 fps= 71 q=-1.0 size=  128000KiB time=00:01:14.12 bitrate=...
video:245900KiB audio:15300KiB subtitle:0KiB other streams:0KiB...

 ▪ Running… (Esc cancels • ↑/↓ scroll)
```

### ⌨️ Keyboard Reference

| Context                        | Keys                      | Action                                        |
| ------------------------------ | ------------------------- | --------------------------------------------- |
| Lists / menus                  | `↑` `↓` or `j` `k`        | Navigate                                      |
| Filterable lists               | `/` then text             | Filter items (File picker, Join selection)    |
| Any menu                       | `Enter`                   | Select                                        |
| Anywhere                       | `Esc`                     | Back / previous step (Cancel while running)   |
| Anywhere                       | `q`                       | Quit ffwiz (cancelled safely mid-run)         |
| Anywhere                       | `Ctrl+C`                  | Cancel the running job                        |
| Join selection                 | `Space`                   | Toggle/select videos (order is kept)          |
| Forms (Trim, Extract, outputs) | `Tab` `Shift+Tab` `↑` `↓` | Move between fields; `Enter` continues        |
| Track editor                   | `k` `r` `c` / `Shift+K` `Shift+R` `Shift+C` | Keep / Remove / Convert selected track; Shift applies to all (`Shift+C` = all of that type) |
| Execution view                 | `↑` `↓`                   | Scroll the log; `Enter` returns when finished |
| Confirm / output screens       | `b` or `Ctrl+G`           | Start the job in the background (survives closing ffwiz / SSH) |
| Background Jobs menu           | `Enter` `x` `s` `r` `-`/`+` `n` | Details / Cancel (confirmed) / Start queued now / Retry / Queue limit / Completion line toggle |

## 🌙 Background runs

Press `b` instead of `Enter` on a confirm screen (`Ctrl+G` while you are editing the file name). You can then quit ffwiz and log out; the job keeps running.

```bash
ffwiz status             # all jobs: progress, speed, ETA
ffwiz status 3 --watch   # follow one job
ffwiz logs 3             # its ffmpeg output
ffwiz cancel 3
```

When a job ends, one line appears in your terminal, whatever you are doing there:

```
ffwiz: done movie.mkv -> movie_hevc_medium.mkv (23m10s)
```

If that terminal is closed, the line goes to the one you used last, or appears the next time you start ffwiz.

- Jobs run one at a time, in order. Change the limit, start a job right away, retry one or turn the line off in **Background Jobs** in the main menu.
- The output gets its name only when it is complete. A failed or cancelled job leaves an existing file untouched.
- ffwiz refuses to start a second run that writes the same file, also from another window. This does not work between separate containers, or if ffwiz cannot write its state folder.
- After a crash or reboot a job is shown as `interrupted`. Nothing restarts by itself; retry starts from the beginning.
- **Linux:** some systems are set to end everything at logout (`KillUserProcesses=yes`). ffwiz warns you when you start a job there.
- **Windows:** surviving an SSH logout and the line in the terminal are not tested yet.
- **Docker:** after you quit ffwiz, the container stays until the jobs are done. Detach with `Ctrl+P` `Ctrl+Q` and check with `docker exec <container> ffwiz status`. Stopping the container stops the jobs.

## ⚡ Encoders and hardware acceleration

Every screen that re-encodes video uses a working hardware encoder by default (NVIDIA NVENC, VAAPI, Intel Quick Sync or Apple VideoToolbox, H.264 and HEVC; NVENC also AV1 on RTX 40 and newer) and falls back to software. Each one is verified with a trial encode, not just looked up in the FFmpeg build. Hardware is far faster, but can need more space than software for the same quality; how much depends on the GPU.

The default codec is **HEVC** for Compress and Batch. The edit screens (resize, crop, rotate, flip, trim, burn-in, speed, reverse) and Join use HEVC when the GPU can encode it, and H.264 otherwise, because software HEVC is several times slower. HDR sources default to HEVC too. WebM outputs use VP9, and containers such as AVI use H.264, whatever the source.

The last step of each screen shows what it will encode with, in a **Video:** (and, where audio is re-encoded, **Audio:**) row: `Tab` to it and press `Enter`, or press `Ctrl+E`.

**Encoder settings** (those rows; in Modify Tracks `s` on a codec, or the menu entry below the list) let you change codec, engine, quality and speed. **Advanced** adds the exact quality value, bit depth, GPU/CPU decoding and your own FFmpeg options. For audio it offers codec, bitrate and downmix.

If hardware is not offered, ffwiz says why. The usual causes on Linux:

- **No permission on `/dev/dri/renderD128`:** `sudo usermod -aG render $USER`, then log in again.
- **The VAAPI driver fails to start:** it is older than your GPU. For example, the `intel-media-va-driver` 24.1 in Ubuntu 24.04 does not start on an Intel N150. Install a newer driver (on Ubuntu 24.04, `sudo add-apt-repository ppa:kobuk-team/intel-graphics && sudo apt install intel-media-va-driver-non-free libmfx-gen1.2`), or run ffwiz with an FFmpeg that bundles one (`PATH=/usr/lib/jellyfin-ffmpeg:$PATH ffwiz`).
- **Docker:** pass the device in, plus the group that owns it, since the container does not run as root: `--device /dev/dri --group-add "$(stat -c %g /dev/dri/renderD128)"`. Add `--user "$(id -u):$(id -g)"` so it can write next to your files. Use the image for your GPU (see [Docker](#3-docker)).
- **NVIDIA:** the driver has to be recent enough for your FFmpeg, and in Docker needs `--gpus all` with the `-nvidia` image.

NVIDIA support has not been run on real hardware yet. If something fails on your card, please [open an issue](https://github.com/fsx8/ffwiz/issues) with the `ffmpeg_log.txt` from that run.

**What your FFmpeg is built with** matters too. Homebrew's `ffmpeg` formula leaves out libass and libvorbis, so it cannot burn in subtitles or encode Vorbis. ffwiz says so for burn-in and does not offer Vorbis. For both, install `ffmpeg-full` and put it first on your `PATH`:

```bash
brew install ffmpeg-full
PATH="$(brew --prefix ffmpeg-full)/bin:$PATH" ffwiz
```

`ffwiz --print` does not look for hardware and keeps printing software H.264 commands.

## 🤝 Contributing

Contributions are welcome! Please see the [Contributing Guidelines](CONTRIBUTING.md) for more information.

## 🧪 Development

Requirements: a Go toolchain (**1.25+**, see `go.mod`) and FFmpeg/ffprobe in your `PATH` (ffmpeg 4.x is the compatibility floor).

### Run from source

```bash
git clone https://github.com/fsx8/ffwiz.git
cd ffwiz
go run ./cmd/ffwiz
```

### Testing

Testing is two-tiered by design:

**Unit tests** — no FFmpeg required — assert on the _generated arguments_ and UI model state. They prove ffwiz builds the right command for every feature:

```bash
go test ./...
```

**Integration tests** execute _real FFmpeg_ through every feature — trim keyframe snapping, join normalization, track editing, a 14-scenario remux matrix (over a 4K HEVC HDR fixture with DTS/EAC3/AAC audio and subtitle tracks), batch/GIF conversion, and live-progress parsing — then **probe the written output files with ffprobe** and assert codecs, stream counts, channel layouts, durations, pixel formats and metadata tags:

```bash
./scripts/testmedia.sh                    # deterministic fixtures into ./testmedia (gitignored, ~25s)
go test -tags=integration ./...           # self-skips if ffmpeg/fixtures are absent
```

Both tiers run in CI on Linux on every push. Windows and macOS run the unit tests and start, cancel and kill real background workers.

### Automated PR review

Pull requests are reviewed by three bots: **CodeRabbit** and **Greptile** (GitHub Apps on their free open-source tiers; config in [`.coderabbit.yaml`](.coderabbit.yaml)) plus **Codex**. Until the repo reaches 10 stars, CodeRabbit is triggered per PR with a `@coderabbitai review` comment; Codex and Greptile review automatically.

### Demo generation

The screencast above lives at `docs/demo.gif` and can be regenerated from the [vhs](https://github.com/charmbracelet/vhs) script after building the binary (requires local `ffmpeg`):

```bash
go build -o ffwiz ./cmd/ffwiz
vhs docs/demo.tape
```

## 📄 License

This project is licensed under the MIT License. See the [LICENSE](LICENSE) file for details.
