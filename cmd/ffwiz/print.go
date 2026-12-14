package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

const printProbeTimeout = 15 * time.Second

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: ffwiz --print <action> [flags] <file...>

Prints the shell-escaped ffmpeg command(s) without starting the TUI or executing ffmpeg.

Supported actions:
  compress       --crf N (23) --preset NAME (medium) --target-mb MB (0) -o OUT <file>
  trim           --start T --end T [--accurate] [-o OUT] <file>
  extract-audio  --format mp3|flac|wav|copy (mp3) --track N (0) [-o OUT] <file>
  resize         --width W (-2) --height H (720) [-o OUT] <file>
  rotate         --angle 90|180|270 [-o OUT] <file>
  flip           --dir h|v [-o OUT] <file>
  crop           --w W --h H --x X --y Y [-o OUT] <file>
  speed          --factor F (0.25-4.0) [-o OUT] <file>
  reverse        [-o OUT] <file>
  mute           [-o OUT] <file>
  loudnorm       --lufs I (-16) --tp TP (-1.5) --lra LRA (11) [-o OUT] <file>
  screenshot     --at T --format png|jpg (png) [-o OUT] <file>
  burn-subs      [--sub-file PATH | --sub-index N] [-o OUT] <file>

Unsupported interactive-only actions:
  tracks (interactive per-track editor), batch (directory loop), metadata (tag editor), join`)
}

// runPrint implements `ffwiz --print <action> [flags] <file>` headlessly and
// returns the process exit code (0 on success, 2 on usage error, 1 on probe/logic error).
func runPrint(ctx context.Context, prober ffprobe.Prober, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stderr)
		if len(args) == 0 {
			return 2
		}
		return 0
	}

	action := args[0]
	rest := args[1:]

	emit := func(cmd ffx.Cmd) int {
		if len(cmd.Args) == 0 {
			fmt.Fprintln(stderr, "error: invalid arguments for action", action)
			return 2
		}
		fmt.Fprintln(stdout, execx.Cmd{Name: "ffmpeg", Args: cmd.Args}.String())
		return 0
	}

	probe := func(path string) (*ffprobe.ProbeResult, error) {
		if prober == nil {
			return nil, fmt.Errorf("ffprobe unavailable")
		}
		pctx, cancel := context.WithTimeout(ctx, printProbeTimeout)
		defer cancel()
		return prober.Probe(pctx, path)
	}

	switch action {
	case "compress":
		fs := flag.NewFlagSet("compress", flag.ContinueOnError)
		fs.SetOutput(stderr)
		crf := fs.Int("crf", 23, "CRF value (0-51)")
		preset := fs.String("preset", "medium", "x264/x265 preset")
		targetMB := fs.Float64("target-mb", 0, "target size in MB (enables 2-pass ABR)")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print compress [--crf 23] [--preset medium] [--target-mb MB] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		layout, color := layoutAndColorFromProbe(res)
		if *targetMB > 0 {
			dur, ok := res.Duration()
			if !ok {
				fmt.Fprintln(stderr, "error: could not determine media duration")
				return 1
			}
			audios := res.StreamsOfType("audio")
			bitrates := make([]string, len(audios))
			for i, a := range audios {
				bitrates[i] = a.BitRate
			}
			audioKbps := ffx.EstimateAudioBitrateKbps(bitrates)
			plan, err := ffx.ComputeTargetSizePlan(*targetMB, dur, res.HasVideo(), audioKbps, len(audios))
			if err != nil {
				fmt.Fprintln(stderr, "error:", err)
				return 2
			}
			outPath := *out
			if outPath == "" {
				if res.HasVideo() {
					outPath = filepath.Join(filepath.Dir(in), ffx.TargetSizeOutputName(in, *targetMB))
				} else {
					outPath = filepath.Join(filepath.Dir(in), ffx.TargetSizeAudioOutputName(in, *targetMB))
				}
			}
			if !res.HasVideo() {
				return emit(ffx.BuildAudioTargetSizeCmd(in, plan.AudioBitrateKbps, outPath))
			}
			const passDirPlaceholder = "__FFWIZ_PASSDIR__"
			passLog := passDirPlaceholder + "/pass"
			p1, p2 := ffx.BuildTargetSizeCmds(in, plan.VideoBitrateKbps, *preset, passLog, outPath, layout, color)
			script := execx.FormatTwoPassScript(
				execx.Cmd{Name: "ffmpeg", Args: p1.Args},
				execx.Cmd{Name: "ffmpeg", Args: p2.Args},
				passDirPlaceholder,
			)
			fmt.Fprintln(stdout, script)
			return 0
		}
		if *crf < 0 || *crf > 51 {
			fmt.Fprintln(stderr, "error: --crf must be between 0 and 51")
			return 2
		}
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.CompressOutputName(in, *crf))
		}
		return emit(ffx.BuildCompressCmd(in, *crf, *preset, outPath, layout, color))

	case "trim":
		fs := flag.NewFlagSet("trim", flag.ContinueOnError)
		fs.SetOutput(stderr)
		start := fs.String("start", "", "start timestamp (HH:MM:SS or seconds)")
		end := fs.String("end", "", "end timestamp (HH:MM:SS or seconds)")
		accurate := fs.Bool("accurate", false, "frame-accurate re-encode instead of lossless copy")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 || *start == "" || *end == "" {
			fmt.Fprintln(stderr, "usage: ffwiz --print trim --start T --end T [--accurate] [-o out] <file>")
			return 2
		}
		if err := ffx.ValidateTrim(*start, *end); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 2
		}
		in := fs.Arg(0)
		startSec, _ := ffx.ParseTimeSpec(*start)
		endSec, _ := ffx.ParseTimeSpec(*end)
		if *accurate {
			res, err := probe(in)
			if err != nil {
				fmt.Fprintln(stderr, "probe error:", err)
				return 1
			}
			layout, color := layoutAndColorFromProbe(res)
			outPath := *out
			if outPath == "" {
				outPath = filepath.Join(filepath.Dir(in), ffx.AccurateTrimOutputName(in))
			}
			return emit(ffx.BuildAccurateTrimCmd(in, ffx.FormatTimeSpec(startSec), ffx.FormatTimeSpec(endSec), outPath, layout, color))
		}
		snapped := startSec
		if prober != nil {
			pctx, cancel := context.WithTimeout(ctx, printProbeTimeout)
			kf, err := prober.Keyframes(pctx, in, startSec)
			cancel()
			if err == nil && len(kf) > 0 {
				snapped = ffx.SnapToKeyframe(startSec, kf)
			}
		}
		if snapped >= endSec {
			fmt.Fprintln(stderr, "error: snapped start is not before end")
			return 1
		}
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.TrimOutputName(in))
		}
		return emit(ffx.BuildTrimCmd(in, ffx.FormatTimeSpec(snapped), ffx.FormatTimeSpec(endSec), outPath))

	case "extract-audio":
		fs := flag.NewFlagSet("extract-audio", flag.ContinueOnError)
		fs.SetOutput(stderr)
		format := fs.String("format", "mp3", "output format: mp3, flac, wav, or copy")
		track := fs.Int("track", 0, "0-based audio track index")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print extract-audio [--format mp3|flac|wav|copy] [--track 0] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		audios := res.StreamsOfType("audio")
		if len(audios) == 0 {
			fmt.Fprintln(stderr, "error: no audio stream found")
			return 1
		}
		if *track < 0 || *track >= len(audios) {
			fmt.Fprintf(stderr, "error: --track %d out of range (file has %d audio tracks)\n", *track, len(audios))
			return 2
		}
		sel := audios[*track]
		ext := *format
		if *format == "copy" {
			ext = ffx.CopyAudioExtFor(sel.CodecName)
		}
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.ExtractAudioOutputName(in, ext))
		}
		if *format == "copy" && !ffx.CanCopyAudioToOutput(sel.CodecName, outPath) {
			fmt.Fprintf(stderr, "error: cannot stream-copy %s into %s\n", sel.CodecName, filepath.Ext(outPath))
			return 2
		}
		codec := ""
		if *format == "wav" {
			bits, _ := strconv.Atoi(strings.TrimSpace(sel.BitsPerRawSample))
			codec = ffx.WavCodecForDepth(bits, sel.SampleFmt)
		}
		return emit(ffx.BuildExtractAudioCmd(in, *format, outPath, sel.Index, codec))

	case "resize":
		fs := flag.NewFlagSet("resize", flag.ContinueOnError)
		fs.SetOutput(stderr)
		w := fs.Int("width", -2, "target width (-2 for auto)")
		h := fs.Int("height", 720, "target height (-2 for auto)")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print resize [--width -2] [--height 720] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		layout, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			label := fmt.Sprintf("%dx%d", *w, *h)
			if *w == -2 && *h > 0 {
				label = fmt.Sprintf("%dp", *h)
			}
			outPath = filepath.Join(filepath.Dir(in), ffx.ResizeOutputName(in, label))
		}
		return emit(ffx.BuildResizeCmd(in, *w, *h, outPath, layout, color))

	case "rotate":
		fs := flag.NewFlagSet("rotate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		angle := fs.Int("angle", 90, "rotation angle: 90, 180, or 270")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print rotate --angle 90|180|270 [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		layout, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.RotateOutputName(in, *angle))
		}
		return emit(ffx.BuildRotateCmd(in, *angle, outPath, layout, color))

	case "flip":
		fs := flag.NewFlagSet("flip", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dir := fs.String("dir", "h", "flip direction: h or v")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print flip --dir h|v [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		layout, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.FlipOutputName(in, *dir))
		}
		return emit(ffx.BuildFlipCmd(in, *dir, outPath, layout, color))

	case "crop":
		fs := flag.NewFlagSet("crop", flag.ContinueOnError)
		fs.SetOutput(stderr)
		w := fs.Int("w", 0, "crop width")
		h := fs.Int("h", 0, "crop height")
		x := fs.Int("x", 0, "crop x offset")
		y := fs.Int("y", 0, "crop y offset")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 || *w <= 0 || *h <= 0 {
			fmt.Fprintln(stderr, "usage: ffwiz --print crop --w W --h H [--x 0] [--y 0] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		layout, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.CropOutputName(in))
		}
		return emit(ffx.BuildCropCmd(in, *x, *y, *w, *h, outPath, layout, color))

	case "speed":
		fs := flag.NewFlagSet("speed", flag.ContinueOnError)
		fs.SetOutput(stderr)
		factor := fs.Float64("factor", 2.0, "speed factor (0.25-4.0)")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print speed --factor 2.0 [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		_, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.SpeedOutputName(in, *factor))
		}
		nAudio := len(res.StreamsOfType("audio"))
		if !res.HasVideo() {
			return emit(ffx.BuildAudioSpeedCmd(in, *factor, nAudio, outPath))
		}
		return emit(ffx.BuildSpeedCmd(in, *factor, res.HasAudio(), nAudio, outPath, color))

	case "reverse":
		fs := flag.NewFlagSet("reverse", flag.ContinueOnError)
		fs.SetOutput(stderr)
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print reverse [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		_, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.ReverseOutputName(in))
		}
		nAudio := len(res.StreamsOfType("audio"))
		if !res.HasVideo() {
			return emit(ffx.BuildAudioReverseCmd(in, nAudio, outPath))
		}
		dur, _ := res.Duration()
		return emit(ffx.BuildReverseCmd(in, res.HasAudio(), nAudio, dur, 0, outPath, color))

	case "mute":
		fs := flag.NewFlagSet("mute", flag.ContinueOnError)
		fs.SetOutput(stderr)
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print mute [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.MuteOutputName(in))
		}
		return emit(ffx.BuildMuteCmd(in, outPath))

	case "loudnorm":
		fs := flag.NewFlagSet("loudnorm", flag.ContinueOnError)
		fs.SetOutput(stderr)
		lufs := fs.Float64("lufs", -16, "target integrated loudness (LUFS)")
		tp := fs.Float64("tp", -1.5, "true peak ceiling (dBTP)")
		lra := fs.Float64("lra", 11, "loudness range target (LU)")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print loudnorm [--lufs -16] [--tp -1.5] [--lra 11] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		if !res.HasAudio() {
			fmt.Fprintln(stderr, "error: no audio stream found to normalize")
			return 1
		}
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.LoudnormOutputName(in))
		}
		return emit(ffx.BuildLoudnormCmd(in, res.HasVideo(), len(res.StreamsOfType("audio")), *lufs, *tp, *lra, outPath))

	case "screenshot":
		fs := flag.NewFlagSet("screenshot", flag.ContinueOnError)
		fs.SetOutput(stderr)
		at := fs.String("at", "00:00:00", "timestamp (HH:MM:SS or seconds)")
		format := fs.String("format", "png", "image format: png or jpg")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print screenshot --at T [--format png|jpg] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.ScreenshotOutputName(in, *at, *format))
		}
		return emit(ffx.BuildScreenshotCmd(in, *at, outPath))

	case "burn-subs":
		fs := flag.NewFlagSet("burn-subs", flag.ContinueOnError)
		fs.SetOutput(stderr)
		subFile := fs.String("sub-file", "", "external subtitle file (.srt/.ass/.vtt)")
		subIdx := fs.Int("sub-index", 0, "0-based embedded subtitle stream index (si=)")
		out := fs.String("o", "", "output file path")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "usage: ffwiz --print burn-subs [--sub-file PATH | --sub-index 0] [-o out] <file>")
			return 2
		}
		in := fs.Arg(0)
		res, err := probe(in)
		if err != nil {
			fmt.Fprintln(stderr, "probe error:", err)
			return 1
		}
		layout, color := layoutAndColorFromProbe(res)
		outPath := *out
		if outPath == "" {
			outPath = filepath.Join(filepath.Dir(in), ffx.BurnSubtitlesOutputName(in))
		}
		absIn := in
		absSub := *subFile
		if absSub != "" {
			if a, err := filepath.Abs(absSub); err == nil {
				absSub = a
			}
		} else if a, err := filepath.Abs(absIn); err == nil {
			absIn = a
		}
		return emit(ffx.BuildBurnSubtitlesCmd(absIn, absSub, *subIdx, outPath, layout, color))

	default:
		fmt.Fprintf(stderr, "error: unsupported --print action %q\n\n", action)
		printUsage(stderr)
		return 2
	}
}

func layoutAndColorFromProbe(res *ffprobe.ProbeResult) (ffx.StreamLayout, ffx.ColorProps) {
	if res == nil {
		return ffx.StreamLayout{}, ffx.ColorProps{}
	}
	l := ffx.StreamLayout{VideoIndex: -1, Known: true}
	var c ffx.ColorProps
	if v := res.FirstVideo(); v != nil {
		l.VideoIndex = v.Index
		c = ffx.ColorProps{
			Primaries: v.ColorPrimaries,
			Transfer:  v.ColorTransfer,
			Space:     v.ColorSpace,
			PixFmt:    v.PixFmt,
		}
		if md, ok := v.MasteringDisplay(); ok {
			c.Master = &ffx.MasterDisplayMeta{
				RedX: md.RedX.Scaled(50000), RedY: md.RedY.Scaled(50000),
				GreenX: md.GreenX.Scaled(50000), GreenY: md.GreenY.Scaled(50000),
				BlueX: md.BlueX.Scaled(50000), BlueY: md.BlueY.Scaled(50000),
				WhiteX: md.WhiteX.Scaled(50000), WhiteY: md.WhiteY.Scaled(50000),
				MinLum: md.MinLuminance.Scaled(10000), MaxLum: md.MaxLuminance.Scaled(10000),
			}
		}
		if cl, ok := v.ContentLight(); ok {
			c.Light = &ffx.ContentLightMeta{
				MaxCLL:  cl.MaxContent.Scaled(1),
				MaxFALL: cl.MaxAverage.Scaled(1),
			}
		}
	}
	for _, s := range res.StreamsOfType("audio") {
		l.AudioCodecs = append(l.AudioCodecs, s.CodecName)
		l.AudioLayouts = append(l.AudioLayouts, s.ChannelLayout)
	}
	for _, s := range res.StreamsOfType("subtitle") {
		l.SubtitleCodecs = append(l.SubtitleCodecs, s.CodecName)
	}
	return l, c
}
