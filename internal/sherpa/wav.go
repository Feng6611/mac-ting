//go:build darwin && (arm64 || amd64)

package sherpa

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"runtime"
)

// wavPCM returns a reader restricted to the mono PCM data chunk.
func wavPCM(f *os.File) (*io.SectionReader, error) {
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var header [12]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	end := int64(le.Uint32(header[4:8])) + 8
	if string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" || end < 12 || end > stat.Size() {
		return nil, fmt.Errorf("invalid RIFF/WAVE header")
	}

	var formatOK bool
	for pos := int64(12); pos+8 <= end; {
		var chunk [8]byte
		if _, err := f.ReadAt(chunk[:], pos); err != nil {
			return nil, err
		}
		size := int64(le.Uint32(chunk[4:]))
		offset := pos + 8
		pos = offset + size + size%2
		if pos > end {
			return nil, fmt.Errorf("truncated WAV chunk %q", chunk[:4])
		}
		switch string(chunk[:4]) {
		case "fmt ":
			var format [16]byte
			if size < int64(len(format)) {
				return nil, fmt.Errorf("truncated WAV format")
			}
			if _, err := f.ReadAt(format[:], offset); err != nil {
				return nil, err
			}
			formatOK = le.Uint16(format[:]) == 1 && le.Uint16(format[2:]) == 1 &&
				le.Uint32(format[4:]) == sampleRate && le.Uint16(format[12:]) == 2 &&
				le.Uint16(format[14:]) == 16
		case "data":
			if !formatOK || size%2 != 0 {
				return nil, fmt.Errorf("expected 16 kHz mono 16-bit PCM WAV")
			}
			return io.NewSectionReader(f, offset, size), nil
		}
	}
	return nil, fmt.Errorf("WAV has no data chunk")
}

func (r *Recognizer) speechSegments(ctx context.Context, source *io.SectionReader) ([]audioSegment, error) {
	a := r.api
	const bufferSeconds = 120
	vad := a.createVAD(&r.vad, bufferSeconds)
	runtime.KeepAlive(&r.vad)
	if vad == 0 {
		return nil, fmt.Errorf("sherpa-onnx could not create the Silero VAD")
	}
	defer a.destroyVAD(vad)

	frames := source.Size() / 2
	shortClip := frames <= 30*sampleRate
	input := bufio.NewReaderSize(io.NewSectionReader(source, 0, source.Size()), 64*1024)
	var segments []audioSegment
	var nonzero bool
	var pcm [2 * vadWindow]byte
	samples := make([]float32, vadWindow)
	for start := int64(0); start < frames; start += vadWindow {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := int(min(vadWindow, frames-start))
		if _, err := io.ReadFull(input, pcm[:2*n]); err != nil {
			return nil, fmt.Errorf("%w: WAV 音频数据不完整（%v）", ErrInvalidAudio, err)
		}
		for i := range n {
			samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
		}
		if shortClip && !nonzero {
			for _, sample := range samples[:n] {
				nonzero = nonzero || sample != 0
			}
		}
		clear(samples[n:])
		a.acceptVAD(vad, &samples[0], vadWindow)
		runtime.KeepAlive(samples)
		// Keep sustained speech within the native ring buffer. A span that
		// resumes immediately after a flush is joined in drainVAD.
		const flushEvery = (bufferSeconds / 2) * sampleRate / vadWindow
		if (start/vadWindow+1)%flushEvery == 0 && start+int64(n) < frames {
			a.flushVAD(vad)
		}
		if err := a.drainVAD(vad, frames, &segments); err != nil {
			return nil, err
		}
	}
	a.flushVAD(vad)
	if err := a.drainVAD(vad, frames, &segments); err != nil {
		return nil, err
	}
	if len(segments) == 0 && nonzero {
		segments = append(segments, audioSegment{end: frames})
	}
	return planSegments(ctx, source, segments)
}
