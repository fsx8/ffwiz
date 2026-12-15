package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

type inspectDoneMsg struct {
	res   *ffprobe.ProbeResult
	err   error
	owner *inspectModel // launching instance; stale results are dropped
}

type inspectModel struct {
	cfg      Config
	filePath string

	loading     bool
	spin        spinner.Model
	vp          viewport.Model
	content     string
	err         string
	style       lipgloss.Style
	probeCancel context.CancelFunc // cancels the in-flight probe on q/Esc
}

func newInspectScreen(cfg Config, filePath string) *inspectModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	return &inspectModel{
		cfg:      cfg,
		filePath: filePath,
		loading:  true,
		spin:     sp,
		style:    lipgloss.NewStyle().Padding(1, 2),
	}
}

func (m *inspectModel) Init() tea.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	m.probeCancel = cancel
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		if m.cfg.Prober == nil {
			return inspectDoneMsg{err: errors.New("ffprobe unavailable"), owner: m}
		}
		res, err := m.cfg.Prober.Probe(ctx, m.filePath)
		return inspectDoneMsg{res: res, err: err, owner: m}
	})
}

func (m *inspectModel) cancelProbe() {
	if m.probeCancel != nil {
		m.probeCancel()
		m.probeCancel = nil
	}
}

func (m *inspectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.vp = viewport.New(dim(msg.Width, 4), dim(msg.Height, 6))
		m.vp.SetContent(m.content)
	case tea.KeyMsg:
		switch msg.String() {
		case "q":
			m.cancelProbe()
			return m, tea.Quit
		case "ctrl+c":
			m.cancelProbe()
			return m, tea.Quit
		case "esc":
			m.cancelProbe()
			return m, pop()
		}
	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
	case inspectDoneMsg:
		if msg.owner != nil && msg.owner != m {
			return m, nil // stale: launched by a popped inspect screen
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		m.content = formatProbe(msg.res)
		m.vp.SetContent(m.content)
		return m, nil
	}

	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

func (m *inspectModel) View() string {
	if m.loading {
		return m.style.Render(m.spin.View() + " Inspecting…\n\nEsc to go back • q to quit")
	}
	if m.err != "" {
		return m.style.Render(lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Render("Error:\n"+sanitizeMultiline(m.err)) + "\n\nEsc to go back • q to quit")
	}
	return m.style.Render(m.vp.View() + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("↑/↓ to scroll • Esc to go back • q to quit"))
}

// hdrLabel classifies HDR color metadata into a short human-readable label.
func hdrLabel(s ffprobe.Stream) string {
	switch s.ColorTransfer {
	case "smpte2084":
		return "HDR10"
	case "arib-std-b67":
		return "HLG"
	}
	return ""
}

// bitrateLabel renders a per-stream bit rate; empty for unknown values.
func bitrateLabel(bitRate string) string {
	n, err := strconv.ParseFloat(bitRate, 64)
	if err != nil || n <= 0 {
		return ""
	}
	if n >= 1_000_000 {
		return fmt.Sprintf("%0.1f Mb/s", n/1_000_000)
	}
	return fmt.Sprintf("%0.0f kb/s", n/1000)
}

func formatProbe(res *ffprobe.ProbeResult) string {
	if res == nil {
		return "No data."
	}

	bold := lipgloss.NewStyle().Bold(true)
	muted := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))

	sizeStr := "unknown"
	if n, err := strconv.ParseFloat(res.Format.Size, 64); err == nil {
		sizeStr = fmt.Sprintf("%0.2f MB", n/(1024*1024))
	}
	durationStr := "unknown"
	if n, err := strconv.ParseFloat(res.Format.Duration, 64); err == nil {
		durationStr = fmt.Sprintf("%0.2f seconds", n)
	}
	bitrateStr := "unknown"
	if n, err := strconv.ParseFloat(res.Format.BitRate, 64); err == nil {
		bitrateStr = fmt.Sprintf("%0.0f kb/s", n/1000)
	}

	var sb strings.Builder
	sb.WriteString(bold.Render("File Information") + "\n")
	sb.WriteString(fmt.Sprintf("%s %s\n", muted.Render("File:"), sanitizeDisplay(res.Format.Filename)))
	sb.WriteString(fmt.Sprintf("%s %s\n", muted.Render("Size:"), sizeStr))
	sb.WriteString(fmt.Sprintf("%s %s\n", muted.Render("Duration:"), durationStr))
	sb.WriteString(fmt.Sprintf("%s %s\n", muted.Render("Format:"), sanitizeDisplay(res.Format.FormatLongName)))
	sb.WriteString(fmt.Sprintf("%s %s\n", muted.Render("Bitrate:"), bitrateStr))

	if len(res.Format.Tags) > 0 {
		keys := make([]string, 0, len(res.Format.Tags))
		for k := range res.Format.Tags {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		sb.WriteString("\n" + bold.Render("Format Tags") + "\n")
		for _, k := range keys {
			sb.WriteString(fmt.Sprintf("  %s %s\n", muted.Render(sanitizeDisplay(k)+":"), sanitizeDisplay(res.Format.Tags[k])))
		}
	}

	writeStreams := func(kind, heading string) {
		var ss []ffprobe.Stream
		for _, s := range res.Streams {
			if s.CodecType == kind {
				ss = append(ss, s)
			}
		}
		if len(ss) == 0 {
			return
		}
		sb.WriteString("\n" + bold.Render(heading) + "\n")
		for _, s := range ss {
			var parts []string
			switch kind {
			case "video":
				parts = []string{
					fmt.Sprintf("#%d", s.Index),
					sanitizeDisplay(s.CodecName),
					fmt.Sprintf("%dx%d", s.Width, s.Height),
				}
				if rot := s.RotationDeg(); rot != 0 {
					dw, dh := s.DisplayDims()
					parts = append(parts, fmt.Sprintf("display %dx%d (rot %d°)", dw, dh, rot))
				}
				if sar := validAspect(s.SampleAspectRatio); sar != "" {
					parts = append(parts, "SAR "+sanitizeDisplay(sar))
				}
				if dar := validAspect(s.DisplayAspectRatio); dar != "" {
					parts = append(parts, "DAR "+sanitizeDisplay(dar))
				}
				if s.RFrameRate != "" {
					parts = append(parts, sanitizeDisplay(s.RFrameRate)+" fps")
				}
				if s.PixFmt != "" {
					parts = append(parts, sanitizeDisplay(s.PixFmt))
				}
				if s.Profile != "" {
					parts = append(parts, sanitizeDisplay(s.Profile))
				}
				if hdr := hdrLabel(s); hdr != "" {
					parts = append(parts, hdr)
				}
			case "audio":
				parts = []string{fmt.Sprintf("#%d", s.Index), sanitizeDisplay(s.CodecName)}
				if s.SampleRate != "" {
					parts = append(parts, sanitizeDisplay(s.SampleRate)+" Hz")
				}
				if s.Channels > 0 {
					ch := fmt.Sprintf("%dch", s.Channels)
					if s.ChannelLayout != "" {
						ch += " (" + sanitizeDisplay(s.ChannelLayout) + ")"
					}
					parts = append(parts, ch)
				}
			case "attachment":
				parts = []string{fmt.Sprintf("#%d", s.Index)}
				if s.CodecName != "" {
					parts = append(parts, sanitizeDisplay(s.CodecName))
				}
				if fn := s.Tags["filename"]; fn != "" {
					parts = append(parts, sanitizeDisplay(fn))
				}
				if mt := s.Tags["mimetype"]; mt != "" {
					parts = append(parts, sanitizeDisplay(mt))
				}
			case "data":
				name := s.CodecName
				if name == "" {
					name = "data"
				}
				parts = []string{fmt.Sprintf("#%d", s.Index), sanitizeDisplay(name)}
				if h := s.Tags["handler_name"]; h != "" {
					parts = append(parts, sanitizeDisplay(h))
				}
			default:
				parts = []string{fmt.Sprintf("#%d", s.Index), sanitizeDisplay(s.CodecName)}
			}
			if lang := s.Tags["language"]; lang != "" {
				parts = append(parts, sanitizeDisplay(lang))
			}
			if title := s.Tags["title"]; title != "" {
				parts = append(parts, fmt.Sprintf("%q", sanitizeDisplay(title)))
			}
			if br := bitrateLabel(s.BitRate); br != "" {
				parts = append(parts, br)
			}
			sb.WriteString(strings.Join(parts, "  ") + "\n")
			if kind == "video" {
				if hdrMeta := formatHDRSideData(s); hdrMeta != "" {
					sb.WriteString("  " + muted.Render(hdrMeta) + "\n")
				}
			}
		}
	}

	writeStreams("video", "VIDEO Streams")
	writeStreams("audio", "AUDIO Streams")
	writeStreams("subtitle", "SUBTITLE Streams")
	writeStreams("attachment", "ATTACHMENT Streams")
	writeStreams("data", "DATA Streams")

	if len(res.Chapters) > 0 {
		sb.WriteString("\n" + bold.Render(fmt.Sprintf("Chapters (%d)", len(res.Chapters))) + "\n")
		for i, ch := range res.Chapters {
			start := formatChapterTime(ch.StartTime)
			end := formatChapterTime(ch.EndTime)
			line := fmt.Sprintf("  %d. %s – %s", i+1, start, end)
			if title := ch.Tags["title"]; title != "" {
				line += "  " + sanitizeDisplay(title)
			}
			sb.WriteString(line + "\n")
		}
	}
	return sb.String()
}

func validAspect(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || v == "0:1" || v == "N/A" {
		return ""
	}
	return v
}

func formatChapterTime(secStr string) string {
	if secs, err := strconv.ParseFloat(strings.TrimSpace(secStr), 64); err == nil && secs >= 0 {
		return formatDur(time.Duration(secs * float64(time.Second)))
	}
	return sanitizeDisplay(secStr)
}

func formatHDRSideData(s ffprobe.Stream) string {
	var parts []string
	if md, ok := s.MasteringDisplay(); ok {
		maxNits := float64(md.MaxLuminance.Scaled(10000)) / 10000.0
		minNits := float64(md.MinLuminance.Scaled(10000)) / 10000.0
		if maxNits > 0 || minNits > 0 {
			parts = append(parts, fmt.Sprintf("Mastering Display: %.4g–%.0f cd/m²", minNits, maxNits))
		}
	}
	if cl, ok := s.ContentLight(); ok {
		maxCLL := cl.MaxContent.Scaled(1)
		maxFALL := cl.MaxAverage.Scaled(1)
		if maxCLL > 0 || maxFALL > 0 {
			parts = append(parts, fmt.Sprintf("MaxCLL %d cd/m², MaxFALL %d cd/m²", maxCLL, maxFALL))
		}
	}
	return strings.Join(parts, " • ")
}
