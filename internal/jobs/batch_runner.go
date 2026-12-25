package jobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
	"github.com/fsx8/ffwiz/internal/media"
)

// GifSinglePassMaxDur bounds the single-pass split+palettegen+paletteuse GIF
// optimization so long videos fall back to the memory-bounded two-pass flow.
const GifSinglePassMaxDur = 60 * time.Second

// BatchProgress reports live per-file progress during a batch conversion.
type BatchProgress struct {
	Name    string
	Idx     int // 1-based file index
	Total   int
	OK      int // files finished so far
	Fail    int
	Skipped int
	Stage   string
	Pct     float64
	Speed   float64
}

// BatchResult is the summary returned by RunBatch.
type BatchResult struct {
	OK        int
	Fail      int
	Skipped   int
	Warned    int
	Last      string
	Tail      []string
	Err       error
	Cancelled bool
}

// BatchRunOptions configures RunBatch for foreground or background use.
type BatchRunOptions struct {
	UseTempOutput bool
	TempTag       string // Plan.TempTag
	ProbeTimeout  time.Duration

	// ResolveEncode optionally computes per-file ffx.Reencode (used by the
	// foreground screen which has live encoderCaps). When nil, RunBatch builds
	// ffx.Reencode from BatchPlan.Video / BatchPlan.Audio and the file's
	// probed ColorProps.
	ResolveEncode func(outPath string, color ffx.ColorProps) ffx.Reencode

	OnProgress func(BatchProgress)
	OnLog      func(line string)
	// OnTempOutput reports a temporary file before it is written (active) and
	// after it is gone.
	OnTempOutput func(path string, active bool)
}

// IsOwnBatchOutput reports whether name looks like a file this tool's batch
// conversion produced (foo.ext -> foo_batch.ext).
func IsOwnBatchOutput(name string) bool {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	return strings.HasSuffix(strings.ToLower(stem), "_batch")
}

// IsBatchAudioFormat reports whether format is an audio-only batch target.
func IsBatchAudioFormat(format string) bool {
	switch format {
	case "mp3", "flac", "wav":
		return true
	default:
		return false
	}
}

// IsBatchVideoFormat reports whether format is a video container batch target.
func IsBatchVideoFormat(format string) bool {
	switch format {
	case "mp4", "mkv", "mov", "avi", "webm":
		return true
	default:
		return false
	}
}

// SkipsBatchConversion reports whether a file whose extension already matches
// the target format should be left alone.
func SkipsBatchConversion(format string, quality ffx.BatchVideoQuality) bool {
	return quality == ffx.QualitySame || IsBatchAudioFormat(format) || format == "gif"
}

// BatchConcurrency returns the worker count for a batch conversion.
func BatchConcurrency(format string, quality ffx.BatchVideoQuality) int {
	cpus := runtime.NumCPU()
	if cpus < 1 {
		cpus = 1
	}
	if quality == ffx.QualitySame || IsBatchAudioFormat(format) || format == "gif" {
		if cpus > 4 {
			return 4
		}
		return cpus
	}
	if cpus >= 8 {
		return 2
	}
	return 1
}

// DedupeBatchOutputName returns canonical unless an earlier file in this run
// already claimed it, inserting the next free numeric infix before _batch.
func DedupeBatchOutputName(canonical string, used map[string]bool) string {
	if !used[canonical] {
		return canonical
	}
	ext := filepath.Ext(canonical)
	base := strings.TrimSuffix(strings.TrimSuffix(canonical, ext), "_batch")
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s_%d_batch%s", base, n, ext)
		if !used[cand] {
			return cand
		}
	}
}

// BatchStreamInfo collects the probe-derived stream layout the copy preset adapts to.
func BatchStreamInfo(res *ffprobe.ProbeResult) ffx.BatchStreamInfo {
	var info ffx.BatchStreamInfo
	for _, s := range res.VideoStreams() {
		info.VideoCodecs = append(info.VideoCodecs, s.CodecName)
	}
	for _, s := range res.StreamsOfType("audio") {
		info.AudioCodecs = append(info.AudioCodecs, s.CodecName)
		info.AudioLayouts = append(info.AudioLayouts, s.ChannelLayout)
		info.AudioChannels = append(info.AudioChannels, s.Channels)
	}
	for _, s := range res.StreamsOfType("subtitle") {
		info.SubtitleCodecs = append(info.SubtitleCodecs, s.CodecName)
	}
	return info
}

// ColorPropsFromStream converts a probed video stream's color description.
func ColorPropsFromStream(s ffprobe.Stream) ffx.ColorProps {
	c := ffx.ColorProps{
		Primaries: s.ColorPrimaries,
		Transfer:  s.ColorTransfer,
		Space:     s.ColorSpace,
		PixFmt:    s.PixFmt,
	}
	if md, ok := s.MasteringDisplay(); ok {
		c.Master = &ffx.MasterDisplayMeta{
			RedX:   md.RedX.Scaled(50000),
			RedY:   md.RedY.Scaled(50000),
			GreenX: md.GreenX.Scaled(50000),
			GreenY: md.GreenY.Scaled(50000),
			BlueX:  md.BlueX.Scaled(50000),
			BlueY:  md.BlueY.Scaled(50000),
			WhiteX: md.WhiteX.Scaled(50000),
			WhiteY: md.WhiteY.Scaled(50000),
			MinLum: md.MinLuminance.Scaled(10000),
			MaxLum: md.MaxLuminance.Scaled(10000),
		}
	}
	if cl, ok := s.ContentLight(); ok {
		c.Light = &ffx.ContentLightMeta{
			MaxCLL:  cl.MaxContent.Scaled(1),
			MaxFALL: cl.MaxAverage.Scaled(1),
		}
	}
	return c
}

func snapshotFile(path string) (bool, time.Time) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, time.Time{}
	}
	return true, fi.ModTime()
}

func removePartialFile(path string, existed bool, modTime time.Time) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	if existed && fi.ModTime().Equal(modTime) {
		return
	}
	_ = os.Remove(path)
}

// RunBatch converts every media file in plan.Dir using a bounded worker pool.
// Both the foreground batch screen and the background worker call this function.
func RunBatch(ctx context.Context, runner execx.Runner, prober ffprobe.Prober, plan BatchPlan, opts BatchRunOptions) BatchResult {
	dir := plan.Dir
	format := plan.Format
	quality := plan.Quality
	probeT := opts.ProbeTimeout
	if probeT <= 0 {
		probeT = 30 * time.Second
	}

	files := plan.Files
	if files == nil {
		var err error
		files, err = media.ListMediaFiles(dir)
		if err != nil {
			return BatchResult{Err: err}
		}
	}

	logf := func(formatStr string, args ...any) {
		if opts.OnLog != nil {
			opts.OnLog(fmt.Sprintf(formatStr, args...))
		}
	}
	var mu sync.Mutex
	okCount, failCount, skippedCount, warnedCount := 0, 0, 0, 0
	sendProg := func(p BatchProgress) {
		if opts.OnProgress != nil {
			mu.Lock()
			p.OK, p.Fail, p.Skipped = okCount, failCount, skippedCount
			mu.Unlock()
			opts.OnProgress(p)
		}
	}
	tempOutput := func(path string, active bool) {
		if opts.OnTempOutput != nil {
			opts.OnTempOutput(path, active)
		}
	}
	statuses := make([]string, len(files))
	var tail []string
	addTail := func(line string) {
		if line == "" {
			return
		}
		clean := SanitizeTerminalText(line)
		mu.Lock()
		if len(tail) < 400 {
			tail = append(tail, clean)
		}
		mu.Unlock()
	}
	cancelled := false
	total := len(files)
	if total > 0 {
		sendProg(BatchProgress{Name: "", Idx: 0, Total: total})
	}

	type batchJob struct {
		idx     int
		name    string
		inPath  string
		outName string
		outPath string
	}
	usedOutputs := map[string]bool{}
	jobsList := make([]batchJob, 0, len(files))
	for i, f := range files {
		if IsOwnBatchOutput(f) {
			skippedCount++
			statuses[i] = "skipped " + f + " (previous batch output)"
			continue
		}
		if strings.TrimPrefix(strings.ToLower(filepath.Ext(f)), ".") == format && SkipsBatchConversion(format, quality) {
			skippedCount++
			statuses[i] = "skipped " + f + " (already " + format + ")"
			continue
		}
		inPath := filepath.Join(dir, f)
		outName := DedupeBatchOutputName(ffx.BatchOutputName(inPath, format), usedOutputs)
		usedOutputs[outName] = true
		jobsList = append(jobsList, batchJob{
			idx:     i,
			name:    f,
			inPath:  inPath,
			outName: outName,
			outPath: filepath.Join(dir, outName),
		})
	}

	workers := plan.Workers
	if workers <= 0 {
		workers = BatchConcurrency(format, quality)
	}
	if workers > len(jobsList) && len(jobsList) > 0 {
		workers = len(jobsList)
	}
	if workers < 1 {
		workers = 1
	}

	processJob := func(job batchJob) {
		if ctx.Err() != nil {
			mu.Lock()
			cancelled = true
			mu.Unlock()
			return
		}
		f := job.name
		inPath := job.inPath
		outName := job.outName
		finalOutPath := job.outPath

		var res *ffprobe.ProbeResult
		var perr error
		if prober == nil {
			perr = errors.New("ffprobe unavailable")
		} else {
			pctx, pcancel := context.WithTimeout(ctx, probeT)
			res, perr = prober.Probe(pctx, inPath)
			pcancel()
		}
		if perr != nil {
			mu.Lock()
			failCount++
			if errors.Is(perr, context.DeadlineExceeded) {
				statuses[job.idx] = "probe timed out " + f
			} else {
				statuses[job.idx] = "probe failed " + f
			}
			mu.Unlock()
			if errors.Is(perr, context.DeadlineExceeded) {
				addTail("probe timed out: " + f)
				logf("batch: probe timed out for %s: %v", inPath, perr)
			} else {
				addTail("probe failed: " + f)
				logf("batch: probe failed for %s: %v", inPath, perr)
			}
			return
		}
		hasAudio, hasVideo := res.HasAudio(), res.HasVideo()

		if IsBatchAudioFormat(format) {
			if !hasAudio {
				mu.Lock()
				skippedCount++
				statuses[job.idx] = "skipped " + f + " (no audio)"
				mu.Unlock()
				return
			}
		} else if !hasVideo {
			mu.Lock()
			skippedCount++
			statuses[job.idx] = "skipped " + f + " (no video)"
			mu.Unlock()
			return
		}

		var color ffx.ColorProps
		if s := res.FirstVideo(); s != nil {
			color = ColorPropsFromStream(*s)
		}
		var encode ffx.Reencode
		if opts.ResolveEncode != nil {
			encode = opts.ResolveEncode(finalOutPath, color)
		} else {
			encode.Color = color
			if plan.HasVideoEncode && plan.Video != nil {
				v := *plan.Video
				if color.HDR() && plan.VideoHDR != nil {
					v = *plan.VideoHDR
				}
				encode.Video = &v
			}
			if plan.HasAudioEncode && plan.Audio != nil {
				a := *plan.Audio
				encode.Audio = &a
			}
		}
		if IsBatchVideoFormat(format) && quality != ffx.QualitySame {
			if s := res.FirstVideo(); s != nil && ffx.IsHDRVideo(s.PixFmt, s.ColorTransfer) &&
				(encode.Video == nil || !ffx.ResolveVideoForContainer(*encode.Video, finalOutPath).TenBit(encode.Color)) {
				mu.Lock()
				warnedCount++
				mu.Unlock()
				addTail(fmt.Sprintf("note: %s is HDR/10-bit (%s); re-encoded to 8-bit SDR", f, s.PixFmt))
				logf("batch: %s is HDR/10-bit (%s, %s) and will be re-encoded to 8-bit SDR", f, s.PixFmt, s.ColorTransfer)
			}
		}

		writePath := finalOutPath
		var outExisted bool
		var outModTime time.Time
		if opts.UseTempOutput {
			writePath = TempOutputPath(opts.TempTag, finalOutPath)
			tempOutput(writePath, true)
			defer tempOutput(writePath, false)
		} else {
			outExisted, outModTime = snapshotFile(finalOutPath)
		}

		commitOrCleanup := func(exitCode int, runErr error) error {
			if !opts.UseTempOutput {
				if runErr != nil && exitCode != 0 {
					removePartialFile(finalOutPath, outExisted, outModTime)
				}
				return runErr
			}
			if IsCompleteExit(exitCode, runErr) {
				if err := commitOutput(writePath, finalOutPath); err != nil {
					_ = os.Remove(writePath)
					return err
				}
				return nil
			}
			_ = os.Remove(writePath)
			return runErr
		}

		fileDur := time.Duration(0)
		if d, ok := res.Duration(); ok {
			fileDur = time.Duration(d * float64(time.Second))
		}

		stderrLog := func(line string) {
			addTail(line)
			if line != "" && opts.OnLog != nil {
				opts.OnLog(line)
			}
		}
		newTracker := func(stage string) (*ffx.ProgressTracker, func(line string)) {
			tr := &ffx.ProgressTracker{}
			return tr, func(line string) {
				if s, ok := tr.Observe(line); ok && strings.HasPrefix(strings.TrimSpace(line), "progress=") {
					sendProg(BatchProgress{
						Name:  f,
						Idx:   job.idx + 1,
						Total: total,
						Stage: stage,
						Pct:   s.Percent(fileDur),
						Speed: s.Speed,
					})
				}
			}
		}

		if format == "gif" {
			if fileDur > 0 && fileDur <= GifSinglePassMaxDur {
				_, onProg := newTracker("")
				args := ffx.AddProgressArgs(ffx.BuildGifSinglePassCmd(inPath, writePath).Args)
				exitCode, err := runner.RunStreaming(ctx, execx.Cmd{Name: "ffmpeg", Args: args}, onProg, stderrLog)
				if err = commitOrCleanup(exitCode, err); err != nil {
					mu.Lock()
					failCount++
					statuses[job.idx] = "failed gif for " + f
					if ctx.Err() != nil {
						cancelled = true
					}
					mu.Unlock()
					logf("batch: gif conversion failed for %s: %v", inPath, err)
					return
				}
				mu.Lock()
				okCount++
				statuses[job.idx] = "converted " + f + " -> " + outName
				mu.Unlock()
				return
			}

			paletteFile, terr := os.CreateTemp(dir, ".ffwiz-palette-*.png")
			if terr != nil {
				mu.Lock()
				failCount++
				statuses[job.idx] = "failed palette for " + f
				mu.Unlock()
				logf("batch: palette temp file failed for %s: %v", inPath, terr)
				return
			}
			palette := paletteFile.Name()
			_ = paletteFile.Close()
			tempOutput(palette, true)
			removePalette := func() {
				_ = os.Remove(palette)
				tempOutput(palette, false)
			}
			sendProg(BatchProgress{Name: f, Idx: job.idx + 1, Total: total, Stage: "palette"})
			_, onProg := newTracker("palette")
			args := ffx.AddProgressArgs(ffx.BuildGifPaletteCmd(inPath, palette).Args)
			if _, err := runner.RunStreaming(ctx, execx.Cmd{Name: "ffmpeg", Args: args}, onProg, stderrLog); err != nil {
				removePalette()
				mu.Lock()
				failCount++
				statuses[job.idx] = "failed palette for " + f
				if ctx.Err() != nil {
					cancelled = true
				}
				mu.Unlock()
				logf("batch: palette generation failed for %s: %v", inPath, err)
				return
			}
			_, onProg = newTracker("")
			args = ffx.AddProgressArgs(ffx.BuildGifFromPaletteCmd(inPath, palette, writePath).Args)
			exitCode, err := runner.RunStreaming(ctx, execx.Cmd{Name: "ffmpeg", Args: args}, onProg, stderrLog)
			removePalette()
			if err = commitOrCleanup(exitCode, err); err != nil {
				mu.Lock()
				failCount++
				statuses[job.idx] = "failed gif for " + f
				if ctx.Err() != nil {
					cancelled = true
				}
				mu.Unlock()
				logf("batch: gif conversion failed for %s: %v", inPath, err)
				return
			}
			mu.Lock()
			okCount++
			statuses[job.idx] = "converted " + f + " -> " + outName
			mu.Unlock()
			return
		}

		info := BatchStreamInfo(res)
		cmd := ffx.BuildBatchConvertCmd(inPath, writePath, format, quality, hasAudio, info, encode)
		_, onProg := newTracker("")
		args := ffx.AddProgressArgs(cmd.Args)
		exitCode, err := runner.RunStreaming(ctx, execx.Cmd{Name: "ffmpeg", Args: args}, onProg, stderrLog)
		if err = commitOrCleanup(exitCode, err); err != nil {
			mu.Lock()
			failCount++
			statuses[job.idx] = "failed " + f
			if ctx.Err() != nil {
				cancelled = true
			}
			mu.Unlock()
			logf("batch: conversion failed for %s: %v", inPath, err)
			return
		}
		mu.Lock()
		okCount++
		statuses[job.idx] = "converted " + f + " -> " + outName
		mu.Unlock()
	}

	if workers == 1 {
		for _, job := range jobsList {
			if ctx.Err() != nil {
				cancelled = true
				break
			}
			processJob(job)
		}
	} else {
		jobCh := make(chan batchJob, len(jobsList))
		for _, job := range jobsList {
			jobCh <- job
		}
		close(jobCh)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for job := range jobCh {
					if ctx.Err() != nil {
						mu.Lock()
						cancelled = true
						mu.Unlock()
						return
					}
					processJob(job)
				}
			}()
		}
		wg.Wait()
	}

	last := ""
	if cancelled {
		last = "cancelled"
	} else {
		for i := len(statuses) - 1; i >= 0; i-- {
			if statuses[i] != "" {
				last = statuses[i]
				break
			}
		}
	}
	return BatchResult{
		OK:        okCount,
		Fail:      failCount,
		Skipped:   skippedCount,
		Warned:    warnedCount,
		Last:      last,
		Tail:      tail,
		Cancelled: cancelled,
	}
}
