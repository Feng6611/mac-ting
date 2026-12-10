package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"ting/internal/model"
)

func (s *Service) FormatTranscript(ctx context.Context, id string, opts model.ExportOptions) (string, error) {
	title, transcript, err := s.store.TranscriptForExport(ctx, id)
	if err != nil {
		return "", err
	}
	segments := make([]model.Segment, 0, len(transcript.Segments))
	for _, seg := range transcript.Segments {
		if opts.HighlightedOnly && !seg.Highlighted {
			continue
		}
		if !opts.IncludeNotes {
			seg.Note = ""
		}
		segments = append(segments, seg)
	}

	if opts.Format == model.ExportJSON {
		type jsonSegment struct {
			model.Segment
			Text string `json:"text"`
		}
		data := struct {
			Title      string                  `json:"title"`
			Transcript model.TranscriptSummary `json:"transcript"`
			Segments   []jsonSegment           `json:"segments"`
		}{Title: title, Transcript: transcript.Summary, Segments: make([]jsonSegment, 0, len(segments))}
		for _, seg := range segments {
			data.Segments = append(data.Segments, jsonSegment{Segment: seg, Text: seg.EffectiveText()})
		}
		encoded, err := json.MarshalIndent(data, "", "  ")
		return string(encoded), err
	}

	var out strings.Builder
	switch opts.Format {
	case "", model.ExportMarkdown:
		fmt.Fprintf(&out, "# %s\n\n- 模型：%s\n\n", title, transcript.Summary.ModelName)
	case model.ExportMarkdownPlain:
		fmt.Fprintf(&out, "# %s\n\n", title)
	case model.ExportTXT, model.ExportSRT:
	default:
		return "", fmt.Errorf("不支持的导出格式: %s", opts.Format)
	}
	for i, seg := range segments {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		text := seg.EffectiveText()
		switch opts.Format {
		case model.ExportSRT:
			fmt.Fprintf(&out, "%d\n%s --> %s\n", i+1, srtTime(seg.StartMs), srtTime(seg.EndMs))
			// Blank lines separate cues in SRT, even if the edited text has paragraphs.
			writeSubtitleLines(&out, text)
			if seg.Note != "" {
				writeSubtitleLines(&out, "批注："+seg.Note)
			}
			out.WriteByte('\n')
		case model.ExportTXT:
			if opts.IncludeTimestamps {
				fmt.Fprintf(&out, "[%s] ", minuteTime(seg.StartMs))
			}
			fmt.Fprintln(&out, text)
			if seg.Note != "" {
				fmt.Fprintf(&out, "批注：%s\n", seg.Note)
			}
		default:
			if opts.Format != model.ExportMarkdownPlain {
				fmt.Fprintf(&out, "**[%s]** ", minuteTime(seg.StartMs))
				if seg.Highlighted {
					out.WriteString("★ ")
				}
			}
			fmt.Fprintf(&out, "%s\n\n", text)
			if seg.Note != "" {
				fmt.Fprintf(&out, "> 批注：%s\n\n", strings.ReplaceAll(seg.Note, "\n", "\n> "))
			}
		}
	}
	return out.String(), nil
}

func writeSubtitleLines(out *strings.Builder, text string) {
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			fmt.Fprintln(out, line)
		}
	}
}

func minuteTime(ms int64) string {
	sec := ms / 1000
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func srtTime(ms int64) string {
	return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func (s *Service) ExportTranscript(ctx context.Context, id string, opts model.ExportOptions, path string) error {
	content, err := s.FormatTranscript(ctx, id, opts)
	if err != nil {
		return err
	}
	return withExportFile(ctx, filepath.Dir(path), content, func(tmp string) error {
		return os.Rename(tmp, path)
	})
}

func (s *Service) ExportProject(ctx context.Context, projectID string, opts model.ExportOptions, dir string) (int, error) {
	recordings, err := s.store.Recordings(ctx, model.RecordingFilter{ProjectID: projectID})
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	ext := ".md"
	switch opts.Format {
	case model.ExportTXT:
		ext = ".txt"
	case model.ExportSRT:
		ext = ".srt"
	case model.ExportJSON:
		ext = ".json"
	}
	count := 0
	for _, r := range recordings {
		if r.ActiveTranscriptID == "" {
			continue
		}
		content, err := s.FormatTranscript(ctx, r.ActiveTranscriptID, opts)
		if err != nil {
			return count, err
		}
		base := safeFilename(r.Title)
		err = withExportFile(ctx, dir, content, func(tmp string) error {
			return s.publishProjectExport(ctx, tmp, dir, base, ext)
		})
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func (s *Service) publishProjectExport(ctx context.Context, tmp, dir, base, ext string) error {
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := base + ext
		if n > 1 {
			name = fmt.Sprintf("%s (%d)%s", base, n, ext)
		}
		path := filepath.Join(dir, name)
		// Linking publishes atomically without overwriting existing files.
		err := os.Link(tmp, path)
		if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EPERM) {
			// Some removable volumes do not support hard links.
			if _, err := os.Lstat(path); err == nil {
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return os.Rename(tmp, path)
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
}

func safeFilename(title string) string {
	var name strings.Builder
	for _, r := range title {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			r = '_'
		}
		name.WriteRune(r)
		if name.Len() >= 180 {
			break
		}
	}
	base := strings.TrimFunc(name.String(), func(r rune) bool {
		return r == '.' || unicode.IsSpace(r)
	})
	if base == "" {
		return "录音"
	}
	return base
}

func withExportFile(ctx context.Context, dir, content string, publish func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ting-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := io.WriteString(tmp, content)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish(tmp.Name())
}
