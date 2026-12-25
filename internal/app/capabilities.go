package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// hwProbeTimeout bounds each trial encode. The probes run side by side, so
// a slow GPU driver start is paid once, not per encoder.
const hwProbeTimeout = 10 * time.Second

// encoderStatus is what this machine can do with one encoder.
type encoderStatus struct {
	available bool
	tenBit    bool
	// noGPUFrames means the NVIDIA pipeline that keeps frames on the GPU
	// failed here, so they take the detour through system memory.
	noGPUFrames bool
	// speedDial means this VAAPI encoder takes a speed setting here.
	speedDial bool
	reason    string // why it is unavailable; "" when available or irrelevant
}

// encoderCaps maps encoder names to their status on this machine.
type encoderCaps map[string]encoderStatus

// softwareCaps is the assumption when nothing could be detected: the x264 and
// x265 encoders every mainstream build ships, plus the other software
// encoders ffwiz has always offered.
func softwareCaps() encoderCaps {
	caps := encoderCaps{}
	for _, e := range ffx.VideoEncoders() {
		if e.Engine == ffx.EngineSoftware && e.Name != "libsvtav1" {
			caps[e.Name] = encoderStatus{available: true, tenBit: e.TenBit}
		}
	}
	return caps
}

// enginePreference is the order hardware engines are preferred in; software
// always comes last. An engine missing from the list is not usable there.
func enginePreference(goos string) []ffx.Engine {
	switch goos {
	case "darwin":
		return []ffx.Engine{ffx.EngineVideoToolbox}
	case "windows":
		return []ffx.Engine{ffx.EngineNVENC, ffx.EngineQSV}
	}
	return []ffx.Engine{ffx.EngineNVENC, ffx.EngineVAAPI, ffx.EngineQSV}
}

// hostEnv is the part of the machine detection looks at, injectable in tests.
type hostEnv struct {
	goos      string
	container bool
	// nvidia is set where an NVIDIA GPU or the NVIDIA container image shows,
	// so that NVENC's explanation is the one worth reading.
	nvidia bool
	// intel is set where the VAAPI render node is an Intel GPU.
	intel bool
	// openDevice reports why a render node cannot be used, or nil.
	openDevice func(path string) error
}

func currentHost() hostEnv {
	_, dockerErr := os.Stat("/.dockerenv")
	_, nvidiaErr := os.Stat("/dev/nvidiactl")
	nvidia := nvidiaErr == nil || os.Getenv("NVIDIA_DRIVER_CAPABILITIES") != ""
	vendor, _ := os.ReadFile("/sys/class/drm/" + filepath.Base(ffx.VAAPIDevice) + "/device/vendor")
	intel := strings.TrimSpace(string(vendor)) == "0x8086"
	return hostEnv{goos: runtime.GOOS, container: dockerErr == nil, nvidia: nvidia, intel: intel, openDevice: func(path string) error {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		return f.Close()
	}}
}

// deviceProblem explains why the render node is unusable, or returns "".
func deviceProblem(env hostEnv) string {
	if env.goos != "linux" || env.openDevice == nil {
		return ""
	}
	err := env.openDevice(ffx.VAAPIDevice)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, fs.ErrPermission) && env.container:
		return "no permission to open " + ffx.VAAPIDevice + ". Start the container with " +
			"--group-add $(stat -c %g " + ffx.VAAPIDevice + ")."
	case errors.Is(err, fs.ErrPermission):
		return "no permission to open " + ffx.VAAPIDevice +
			". Run: sudo usermod -aG render $USER, then log in again."
	case errors.Is(err, fs.ErrNotExist):
		return "no GPU render device (" + ffx.VAAPIDevice +
			"). In Docker, start the container with --device /dev/dri."
	}
	return "cannot open " + ffx.VAAPIDevice + ": " + err.Error()
}

// listEncoders parses `ffmpeg -encoders` output into the set of encoder
// names of one kind: "V" for video, "A" for audio.
func listEncoders(output, kind string) map[string]bool {
	found := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.HasPrefix(fields[0], kind) {
			found[fields[1]] = true
		}
	}
	return found
}

// nvidiaFailure explains the common ways NVENC fails to start, or returns "".
func nvidiaFailure(stderr string, container bool) string {
	const inContainer = "use the -nvidia image and start it with --gpus all."
	switch {
	case strings.Contains(stderr, "Cannot load libcuda"), strings.Contains(stderr, "Cannot load nvcuda"):
		if container {
			return "no NVIDIA driver in this container; " + inContainer
		}
		return "no NVIDIA driver found."
	case strings.Contains(stderr, "Cannot load libnvidia-encode"), strings.Contains(stderr, "Cannot load nvEncodeAPI"):
		if container {
			return "the NVIDIA encoding library is missing from this container; " + inContainer
		}
		return "the NVIDIA encoding library (libnvidia-encode) is missing. Install the driver's encode package."
	case strings.Contains(stderr, "required nvenc API version"):
		reason := "the NVIDIA driver is too old for this ffmpeg. Update the driver."
		if _, rest, ok := strings.Cut(stderr, "minimum required Nvidia driver for nvenc is "); ok {
			if version, _, ok := strings.Cut(rest, " or newer"); ok {
				reason = "the NVIDIA driver is too old for this ffmpeg. Update to " + sanitizeDisplay(version) + " or newer."
			}
		}
		return reason
	case strings.Contains(stderr, "CUDA_ERROR_NO_DEVICE"):
		return "no NVIDIA GPU found."
	case strings.Contains(stderr, "OpenEncodeSessionEx failed: out of memory"):
		return "the GPU has no free encoding session. Close other programs that are encoding, then restart ffwiz."
	case strings.Contains(stderr, "No capable devices found"):
		return "this GPU cannot encode this format."
	}
	return ""
}

// probeFailure turns a failed trial encode into an explanation: a known
// cause in plain words, else ffmpeg's most telling line.
func probeFailure(stderr string, err error, container bool) string {
	if reason := nvidiaFailure(stderr, container); reason != "" {
		return reason
	}
	switch {
	case strings.Contains(stderr, "Failed to initialise VAAPI connection"):
		return "the VAAPI driver failed to start. It may be too old for this GPU; " +
			"install a newer intel-media-va-driver (or Mesa), or use an ffmpeg that bundles one."
	case strings.Contains(stderr, "qscale not available"):
		return "constant quality needs an Apple Silicon Mac."
	}
	for _, line := range strings.Split(stderr, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			// Drop the "[encoder @ 0x…] " prefix ffmpeg puts on messages.
			if _, rest, ok := strings.Cut(line, "] "); ok && strings.HasPrefix(line, "[") {
				line = rest
			}
			return sanitizeDisplay(line)
		}
	}
	if err != nil {
		return err.Error()
	}
	return "trial encode failed"
}

// offersAudio reports whether an audio encoder is worth offering: anything
// detection did not find missing.
func (c encoderCaps) offersAudio(name string) bool {
	st, ok := c[name]
	return !ok || st.available
}

// hasFilter reports whether ffmpeg has a filter. When that cannot be found
// out it says yes, and ffmpeg gets to explain.
func hasFilter(ctx context.Context, runner execx.Runner, name string) bool {
	if runner == nil {
		return true
	}
	stdout, _, err := runner.Run(ctx, execx.Cmd{Name: "ffmpeg", Args: []string{"-hide_banner", "-filters"}})
	if err != nil {
		return true
	}
	listed := false
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && strings.Contains(fields[2], "->") {
			if fields[1] == name {
				return true
			}
			listed = true
		}
	}
	return !listed
}

// detectEncoders finds the encoders that actually work on this machine.
func detectEncoders(ctx context.Context, runner execx.Runner, env hostEnv) encoderCaps {
	caps, _ := probeEncoders(ctx, runner, env)
	return caps
}

// probeEncoders is detectEncoders that also reports whether the answer is
// conclusive: false when ffmpeg could not be asked or a probe ran out of time.
func probeEncoders(ctx context.Context, runner execx.Runner, env hostEnv) (encoderCaps, bool) {
	if runner == nil {
		return softwareCaps(), true
	}
	listCtx, cancel := context.WithTimeout(ctx, hwProbeTimeout)
	stdout, _, err := runner.Run(listCtx, execx.Cmd{Name: "ffmpeg", Args: []string{"-hide_banner", "-encoders"}})
	cancel()
	listed := listEncoders(stdout, "V")
	if err != nil || len(listed) == 0 {
		return softwareCaps(), false
	}

	caps := encoderCaps{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var timedOut atomic.Bool
	preference := enginePreference(env.goos)
	devProblem := deviceProblem(env)
	// Consumer NVIDIA drivers cap concurrent encode sessions, some at three;
	// stay below that while probing.
	nvencSlots := make(chan struct{}, 2)
	for _, e := range ffx.VideoEncoders() {
		if e.Engine == ffx.EngineSoftware {
			if listed[e.Name] {
				caps[e.Name] = encoderStatus{available: true, tenBit: e.TenBit}
			}
			continue
		}
		if !slices.Contains(preference, e.Engine) || !listed[e.Name] {
			continue
		}
		if devProblem != "" && (e.Engine == ffx.EngineVAAPI || e.Engine == ffx.EngineQSV) {
			mu.Lock()
			caps[e.Name] = encoderStatus{reason: devProblem}
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(e ffx.VideoEncoder) {
			defer wg.Done()
			if e.Engine == ffx.EngineNVENC {
				nvencSlots <- struct{}{}
				defer func() { <-nvencSlots }()
			}
			run := func(args []string) (string, error) {
				pctx, cancel := context.WithTimeout(ctx, hwProbeTimeout)
				defer cancel()
				_, stderr, err := runner.Run(pctx, execx.Cmd{Name: "ffmpeg", Args: args})
				if err != nil && pctx.Err() != nil {
					timedOut.Store(true)
				}
				return stderr, err
			}
			st := encoderStatus{}
			if stderr, err := run(ffx.TrialEncodeArgs(e, false)); err != nil {
				st.reason = probeFailure(stderr, err, env.container)
			} else {
				st.available = true
				if e.TenBit {
					_, err := run(ffx.TrialEncodeArgs(e, true))
					st.tenBit = err == nil
				}
			}
			if st.available && e.Engine == ffx.EngineNVENC {
				_, err := run(ffx.TrialGPUFrameArgs(e, false))
				if err == nil && st.tenBit {
					_, err = run(ffx.TrialGPUFrameArgs(e, true))
				}
				st.noGPUFrames = err != nil
			}
			if st.available && e.Engine == ffx.EngineVAAPI && env.intel {
				_, err := run(ffx.TrialSpeedArgs(e, false))
				if err == nil && st.tenBit {
					_, err = run(ffx.TrialSpeedArgs(e, true))
				}
				st.speedDial = err == nil
			}
			mu.Lock()
			caps[e.Name] = st
			mu.Unlock()
		}(e)
	}
	wg.Wait()
	// Only the missing audio encoders are recorded: some builds lack one
	// (Homebrew's has no libvorbis).
	if audio := listEncoders(stdout, "A"); len(audio) > 0 {
		for _, name := range audioCodecChoices {
			if !audio[name] {
				caps[name] = encoderStatus{}
			}
		}
	}
	if env.nvidia {
		preferNVENCReason(caps)
	}
	return caps, !timedOut.Load()
}

// preferNVENCReason drops the VAAPI and Quick Sync explanations on an NVIDIA
// machine whose NVENC failed: those engines were never the way to its GPU.
func preferNVENCReason(caps encoderCaps) {
	for _, nv := range ffx.VideoEncoders() {
		if nv.Engine != ffx.EngineNVENC || caps[nv.Name].reason == "" {
			continue
		}
		for _, e := range ffx.VideoEncoders() {
			st, ok := caps[e.Name]
			if ok && !st.available && e.Codec == nv.Codec && e.Engine != ffx.EngineNVENC {
				caps[e.Name] = encoderStatus{}
			}
		}
	}
}

var (
	capsMu    sync.Mutex
	capsCache = map[any]encoderCaps{}
)

// cachedEncoderCaps detects once per runner for the life of the process; an
// inconclusive detection is tried again next time.
func cachedEncoderCaps(ctx context.Context, runner execx.Runner) encoderCaps {
	cacheable := runner != nil && reflect.ValueOf(runner).Comparable()
	if cacheable {
		capsMu.Lock()
		caps, ok := capsCache[runner]
		capsMu.Unlock()
		if ok {
			return caps
		}
	}
	caps, conclusive := probeEncoders(ctx, runner, currentHost())
	if cacheable && conclusive && ctx.Err() == nil {
		capsMu.Lock()
		capsCache[runner] = caps
		capsMu.Unlock()
	}
	return caps
}

// capsMsg delivers a detection result to the wizard that asked for it.
type capsMsg struct {
	caps  encoderCaps
	owner any
}

// detectCapsCmd runs detection off the UI thread.
func detectCapsCmd(ctx context.Context, runner execx.Runner, owner any) tea.Cmd {
	return func() tea.Msg {
		return capsMsg{caps: cachedEncoderCaps(ctx, runner), owner: owner}
	}
}

// encodersFor lists the working encoders of a codec, best first: hardware in
// platform preference order, then software. With needTenBit set, encoders
// that cannot write 10-bit here are left out.
func (c encoderCaps) encodersFor(codec ffx.VideoCodec, goos string, needTenBit bool) []ffx.VideoEncoder {
	var out []ffx.VideoEncoder
	all := ffx.VideoEncoders()
	for _, engine := range append(enginePreference(goos), ffx.EngineSoftware) {
		for _, e := range all {
			st := c[e.Name]
			if e.Codec == codec && e.Engine == engine && st.available && (!needTenBit || st.tenBit) {
				out = append(out, e)
			}
		}
	}
	return out
}

// bestEncoder is the default encoder for a codec on this machine. A source
// that wants 10-bit gets an encoder that can keep it where one exists.
func (c encoderCaps) bestEncoder(codec ffx.VideoCodec, goos string, wantTenBit bool) string {
	if wantTenBit {
		if list := c.encodersFor(codec, goos, true); len(list) > 0 {
			return list[0].Name
		}
	}
	if list := c.encodersFor(codec, goos, false); len(list) > 0 {
		return list[0].Name
	}
	return ffx.SoftwareEncoderFor(codec)
}

// hardwareProblem explains why a codec has no hardware encoder here; "" when
// it has one or no hardware encoder was a candidate at all.
func (c encoderCaps) hardwareProblem(codec ffx.VideoCodec, goos string) string {
	reason := ""
	// VAAPI's explanation is the actionable one on Linux, so it goes first.
	order := []ffx.Engine{ffx.EngineVAAPI, ffx.EngineQSV, ffx.EngineNVENC, ffx.EngineVideoToolbox}
	for _, engine := range order {
		if !slices.Contains(enginePreference(goos), engine) {
			continue
		}
		for _, e := range ffx.VideoEncoders() {
			if e.Codec != codec || e.Engine != engine {
				continue
			}
			st, ok := c[e.Name]
			if st.available {
				return ""
			}
			if ok && reason == "" && st.reason != "" {
				reason = engineLabel(engine) + ": " + st.reason
			}
		}
	}
	return reason
}

// engineLabel is the user-facing engine name.
func engineLabel(e ffx.Engine) string {
	switch e {
	case ffx.EngineNVENC:
		return "NVIDIA NVENC"
	case ffx.EngineVAAPI:
		return "VAAPI"
	case ffx.EngineQSV:
		return "Intel Quick Sync"
	case ffx.EngineVideoToolbox:
		return "Apple VideoToolbox"
	}
	return "Software"
}

// WorkingVideoSettings is the default choice for every video encoder that
// passes detection on this machine, limited to what it can do here, so the
// integration tier can exercise each of them as the UI would.
func WorkingVideoSettings(ctx context.Context, runner execx.Runner) []ffx.VideoSettings {
	var out []ffx.VideoSettings
	caps := detectEncoders(ctx, runner, currentHost())
	for _, e := range ffx.VideoEncoders() {
		if caps[e.Name].available {
			out = append(out, caps.adapt(ffx.DefaultVideoSettings(e.Name)))
		}
	}
	return out
}
