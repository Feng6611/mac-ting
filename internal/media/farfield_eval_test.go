//go:build darwin && (arm64 || amd64)

package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"ting/internal/model"
)

// TestFarfieldEval scores the WAV import and the production worker together.
// Either dataset can be run independently. See docs/farfield-eval.md.
func TestFarfieldEval(t *testing.T) {
	longDir, shortDir, formatsDir := os.Getenv("TING_EVAL_LONG"), os.Getenv("TING_EVAL_SHORT"), os.Getenv("TING_EVAL_FORMATS")
	if longDir == "" && shortDir == "" && formatsDir == "" {
		t.Skip("set TING_EVAL_LONG, TING_EVAL_SHORT or TING_EVAL_FORMATS to a fixture directory")
	}
	helper := os.Getenv("TING_ASR_HELPER")
	if helper == "" {
		t.Fatal("set TING_ASR_HELPER to the built ting-asr binary")
	}
	models := os.Getenv("TING_LIVE_MODELS")
	if models == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		models = filepath.Join(config, "Ting", "models")
	}
	decoder, ok := FindDecoder("")
	if !ok {
		t.Fatal("macOS afconvert not found")
	}

	type fixture struct{ id, audio, ref string }
	var fixtures []fixture
	if longDir != "" {
		fixtures = append(fixtures,
			fixture{"L", filepath.Join(longDir, "aishell4-meeting-L_R003S01C02.orig.flac"), filepath.Join(longDir, "aishell4-meeting-L_R003S01C02.txt")},
			fixture{"S", filepath.Join(longDir, "aishell4-meeting-S_R004S01C01.orig.flac"), filepath.Join(longDir, "aishell4-meeting-S_R004S01C01.txt")},
			fixture{"RAMC", filepath.Join(longDir, "ramc-conversation-1422.wav"), filepath.Join(longDir, "ramc-conversation-1422.txt")},
		)
	}
	if shortDir != "" {
		for i, ext := range []string{"m4a", "mp3", "mp4", "wav", "m4a", "ogg", "m4a"} {
			id := fmt.Sprintf("c%d", i+1)
			ref := filepath.Join(shortDir, fmt.Sprintf("ref%d.txt", i+1))
			if id == "c7" {
				ref = ""
			}
			fixtures = append(fixtures, fixture{id, filepath.Join(shortDir, id+"."+ext), ref})
		}
	}

	// TING_EVAL_FORMATS holds c1.<ext> in other containers. The reference text
	// comes from TING_EVAL_SHORT/ref1.txt; unsupported containers must be rejected.
	if formatsDir != "" && shortDir != "" {
		files, _ := filepath.Glob(filepath.Join(formatsDir, "c1.*"))
		for _, file := range files {
			ext := filepath.Ext(file)
			ref := filepath.Join(shortDir, "ref1.txt")
			if ext == ".mkv" || ext == ".webm" || ext == ".wma" {
				ref = ""
			}
			fixtures = append(fixtures, fixture{"c1" + ext, file, ref})
		}
	}

	output := os.Getenv("TING_EVAL_OUT")
	if output != "" {
		if err := os.MkdirAll(output, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var table strings.Builder
	fmt.Fprintln(&table, "| File | CER | Segments | Wall | Worker peak RSS |")
	fmt.Fprintln(&table, "| --- | ---: | ---: | ---: | ---: |")
	for _, f := range fixtures {
		t.Run(f.id, func(t *testing.T) {
			if _, err := os.Stat(f.audio); err != nil {
				t.Fatal(err)
			}
			wav := filepath.Join(t.TempDir(), "normalized.wav")
			start := time.Now()
			info, err := NormalizeToWAV(t.Context(), decoder, f.audio, wav)
			if f.ref == "" {
				if err == nil {
					t.Fatal("corrupt recording imported successfully")
				}
				if _, statErr := os.Stat(wav); !os.IsNotExist(statErr) {
					t.Fatalf("corrupt import left an output: %v", statErr)
				}
				t.Log(err)
				fmt.Fprintf(&table, "| %s | rejected | — | %.2f s | — |\n", f.id, time.Since(start).Seconds())
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), helper, "transcribe", "-audio", wav,
				"-model-id", "sensevoice-small-int8", "-models-dir", models, "-registry", "../../workers/models.json")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			events, err := cmd.Output()
			wall := time.Since(start)
			if err != nil {
				t.Fatalf("transcribe: %v\n%s\n%s", err, stderr.Bytes(), events)
			}
			if output != "" {
				if err := os.WriteFile(filepath.Join(output, f.id+".jsonl"), events, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var text strings.Builder
			var count int
			var done bool
			var previousEnd int64
			for _, line := range bytes.Split(bytes.TrimSpace(events), []byte("\n")) {
				var event model.WorkerEvent
				if err := json.Unmarshal(line, &event); err != nil {
					t.Fatal(err)
				}
				switch event.Type {
				case "segment":
					if event.StartMs < previousEnd || event.EndMs <= event.StartMs || event.EndMs > info.DurationMs {
						t.Errorf("invalid segment %d timestamps: %d–%d ms", event.Seq, event.StartMs, event.EndMs)
					}
					previousEnd = event.EndMs
					count++
					text.WriteString(event.Text)
				case "done":
					done = true
					if event.SegmentCount != count {
						t.Errorf("worker reported %d segments, received %d", event.SegmentCount, count)
					}
				}
			}
			if !done || count == 0 {
				t.Fatal("worker did not complete with a transcript")
			}
			refBytes, err := os.ReadFile(f.ref)
			if err != nil {
				t.Fatal(err)
			}
			ref := evalCharacters(string(refBytes))
			if len(ref) == 0 {
				t.Fatal("empty reference")
			}
			hyp := evalCharacters(text.String())
			cer := 100 * float64(evalDistance(ref, hyp)) / float64(len(ref))
			rss := cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss // Darwin reports bytes.
			fmt.Fprintf(&table, "| %s | %.2f%% | %d | %.2f s | %.1f MiB |\n",
				f.id, cer, count, wall.Seconds(), float64(rss)/(1024*1024))
		})
	}
	t.Log("\n" + table.String())
}

func evalCharacters(text string) []rune {
	var result []rune
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			result = append(result, r)
		}
	}
	return result
}

func evalDistance(ref, hyp []rune) int {
	row := make([]int, len(hyp)+1)
	for j := range row {
		row[j] = j
	}
	for i, r := range ref {
		prev := row[0]
		row[0] = i + 1
		for j, h := range hyp {
			cost := 0
			if r != h {
				cost = 1
			}
			prev, row[j+1] = row[j+1], min(prev+cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(hyp)]
}
