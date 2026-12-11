package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"

	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ting/internal/model"
)

func archiveBytes(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var raw bytes.Buffer
	w := tar.NewWriter(&raw)
	for _, entry := range entries {
		if err := w.WriteHeader(&entry); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, strings.Repeat("m", int(entry.Size))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// The production path uses Go's bzip2 reader. macOS supplies a compressor
	// to create arbitrary archive fixtures for these tests.
	cmd := exec.Command("/usr/bin/bzip2", "-c")
	cmd.Stdin = &raw
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestMirrorURL(t *testing.T) {
	canonical := "https://origin.example/asr.tar.bz2?v=1"
	for _, tc := range []struct{ mirror, want string }{
		{"", canonical}, {"https://mirror.example///", "https://mirror.example/" + canonical},
		{"https://mirror.example/?url={url}", "https://mirror.example/?url=" + canonical},
	} {
		if got := mirrorURL(canonical, tc.mirror); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestArchiveSafety(t *testing.T) {
	for _, header := range []tar.Header{
		{Name: "../outside", Size: 1},
		{Name: "other/../outside", Size: 1},
		{Name: "/outside", Size: 1},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../outside"},
		{Name: "link", Typeflag: tar.TypeLink, Linkname: "../outside"},
	} {
		t.Run(header.Name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := extractTarBZ2(t.Context(), bytes.NewReader(archiveBytes(t, header)), root); err == nil {
				t.Fatal("accepted unsafe archive")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("extracted entries: %v (%v)", files, err)
			}
		})
	}
}

func TestInstallArchive(t *testing.T) {
	for _, mode := range []string{"flat", "wrapped", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			target := "asr"
			old := writeFixture(t, dir, target+"/model.onnx", "old")
			prefix := ""
			if mode == "wrapped" {
				prefix = target + "/"
			}
			entries := []tar.Header{{Name: prefix + "model.onnx", Size: 5}}
			if mode != "invalid" {
				entries = append(entries, tar.Header{Name: prefix + "tokens.txt", Size: 1})
			}
			writeFixture(t, dir, part, string(archiveBytes(t, entries...)))
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			checks := []string{"model.onnx", "tokens.txt"}
			err = installArchive(t.Context(), root, target, checks)
			want := "mmmmm"
			if mode == "invalid" {
				want = "old"
				if err == nil {
					t.Fatal("accepted incomplete model")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(old); err != nil || string(got) != want {
				t.Fatalf("model=%q err=%v", got, err)
			}
			if _, err := root.Stat(staging); !os.IsNotExist(err) {
				t.Fatalf("staging cleanup: %v", err)
			}
		})
	}
}

func TestDownloadInstallsAndSerializesSharedAssets(t *testing.T) {
	dir := t.TempDir()
	body := archiveBytes(t, tar.Header{Name: "asr/model.onnx", Size: 5})
	var requests atomic.Int32
	received, release := make(chan struct{}), make(chan struct{})
	serve := func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/mirror/https://origin.example/vad.onnx":
			if r.URL.Query().Get("version") != "1" {
				t.Error("canonical query lost")
			}
			close(received)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			io.WriteString(w, "vad")
		case "/mirror/https://origin.example/asr.tar.bz2":
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.Write(body)
		default:
			t.Errorf("unexpected path %s", r.URL)
			http.NotFound(w, r)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(serve))
	defer srv.Close()
	spec := model.ModelSpec{Assets: []model.ModelAsset{
		{ID: "vad", URL: "https://origin.example/vad.onnx?version=1", Archive: "none", TargetDir: "vad", CheckFiles: []string{"vad.onnx"}},
		{ID: "asr", URL: "https://origin.example/asr.tar.bz2", Archive: "tar.bz2", TargetDir: "asr", CheckFiles: []string{"model.onnx"}},
	}}
	type result struct {
		events []model.WorkerEvent
		err    error
	}
	downloadModel := func(ctx context.Context, resultChannel chan<- result) {
		var got result
		got.err = download(ctx, dir, spec, srv.URL+"/mirror/", func(event model.WorkerEvent) { got.events = append(got.events, event) })
		resultChannel <- got
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, second := make(chan result, 1), make(chan result, 1)
	go downloadModel(ctx, first)
	select {
	case <-received:
	case got := <-first:
		t.Fatalf("download returned early: %+v", got)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go downloadModel(ctx, second)
	close(release)
	got, retry := <-first, <-second
	if got.err != nil || retry.err != nil {
		t.Fatalf("download errors: %v, %v", got.err, retry.err)
	}
	if requests.Load() != 2 || len(got.events) != 5 || len(retry.events) != 3 {
		t.Fatalf("requests=%d events=%+v retry=%+v", requests.Load(), got.events, retry.events)
	}
	if got.events[1].Downloaded != 3 || got.events[1].TotalBytes != 3 || got.events[1].Percent != 100 ||
		retry.events[0].Stage != "already_installed" || retry.events[1].Stage != "already_installed" || retry.events[2].Type != "done" {
		t.Fatalf("events=%+v retry=%+v", got.events, retry.events)
	}
	if _, err := os.Stat(filepath.Join(dir, part)); !os.IsNotExist(err) {
		t.Fatalf("partial file cleanup: %v", err)
	}
}

func TestInterruptedDownloadRemovesPartial(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "524288")
		if _, err := io.WriteString(w, strings.Repeat("a", 262144)); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	spec := model.ModelSpec{Assets: []model.ModelAsset{
		{ID: "vad", URL: server.URL + "/vad.onnx", Archive: "none", TargetDir: "vad", CheckFiles: []string{"vad.onnx"}},
	}}
	var canceled bool
	err := download(ctx, dir, spec, "", func(event model.WorkerEvent) {
		if event.Type == "progress" && event.Downloaded == 262144 {
			canceled = true
			cancel()
		}
		if event.Type == "done" {
			t.Error("download reported completion after cancellation")
		}
	})
	if !canceled || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled=%v, err=%v", canceled, err)
	}
	for _, path := range []string{part, "vad/vad.onnx"} {
		if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Fatalf("%s: %v", path, err)
		}
	}
}
