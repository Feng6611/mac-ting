package ui

import (
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
)

// audioPlayer wraps MyGo's pure-Go streaming audio.Player with WSOLA
// pitch-preserving playback speed, A-B segment looping, and safe lifecycle
// management for UI rendering and tests.
type audioPlayer struct {
	mu          sync.Mutex
	path        string
	player      *audio.Player
	durationMs  int64
	positionMs  int64
	playing     bool
	speed       float64
	looping     bool
	loopStartMs int64
	loopEndMs   int64
	errText     string
	stopTick    chan struct{}
	onTick      func()
}

func newAudioPlayer(onTick func()) *audioPlayer {
	return &audioPlayer{
		speed:  1.0,
		onTick: onTick,
	}
}

// Load opens a managed WAV file for streaming playback. Passing the same path
// already loaded is a no-op.
func (p *audioPlayer) Load(path string, fallbackDurationMs int64) {
	p.mu.Lock()
	if p.path == path && (p.player != nil || path == "") {
		if fallbackDurationMs > 0 && p.durationMs == 0 {
			p.durationMs = fallbackDurationMs
		}
		p.mu.Unlock()
		return
	}
	p.closeLocked()
	p.path = path
	p.durationMs = fallbackDurationMs
	p.positionMs = 0
	p.playing = false
	p.errText = ""
	if path == "" {
		p.mu.Unlock()
		return
	}
	f, err := os.Open(path)
	if err != nil {
		p.errText = err.Error()
		p.mu.Unlock()
		return
	}
	pl, err := audio.OpenStream(f)
	if err != nil {
		_ = f.Close()
		p.errText = err.Error()
		p.mu.Unlock()
		return
	}
	pl.SetPreservesPitch(true).SetSpeed(p.speed)
	if d := pl.Duration(); d > 0 {
		p.durationMs = d.Milliseconds()
	}
	if p.looping && p.loopEndMs > p.loopStartMs {
		pl.SetLoop(true).SetLoopRange(
			time.Duration(p.loopStartMs)*time.Millisecond,
			time.Duration(p.loopEndMs)*time.Millisecond,
		)
	}
	p.player = pl
	p.mu.Unlock()
}

func (p *audioPlayer) PlayPause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.player == nil {
		return
	}
	if p.player.Playing() {
		p.positionMs = p.player.Position().Milliseconds()
		p.player.Pause()
		p.playing = false
		p.stopTickerLocked()
		return
	}
	p.player.Play()
	p.playing = true
	p.startTickerLocked()
}

func (p *audioPlayer) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.player == nil {
		return
	}
	if !p.player.Playing() {
		p.player.Play()
	}
	p.playing = true
	p.startTickerLocked()
}

func (p *audioPlayer) Pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.player == nil {
		return
	}
	p.positionMs = p.player.Position().Milliseconds()
	p.player.Pause()
	p.playing = false
	p.stopTickerLocked()
}

func (p *audioPlayer) SeekMs(ms int64, play bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ms < 0 {
		ms = 0
	}
	if p.durationMs > 0 && ms > p.durationMs {
		ms = p.durationMs
	}
	p.positionMs = ms
	if p.player == nil {
		return
	}
	p.player.Seek(time.Duration(ms) * time.Millisecond)
	if play {
		if !p.player.Playing() {
			p.player.Play()
		}
		p.playing = true
		p.startTickerLocked()
	}
}

func (p *audioPlayer) SeekDelta(deltaMs int64) {
	pos, _, _ := p.Snapshot()
	p.SeekMs(pos+deltaMs, false)
}

func (p *audioPlayer) SetSpeed(speed float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if speed <= 0 {
		speed = 1.0
	}
	p.speed = speed
	if p.player != nil {
		p.player.SetPreservesPitch(true).SetSpeed(speed)
	}
}

func (p *audioPlayer) Speed() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.speed
}

func (p *audioPlayer) SetLoop(on bool, startMs, endMs int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.looping = on
	p.loopStartMs = startMs
	p.loopEndMs = endMs
	if p.player == nil {
		return
	}
	if on && endMs > startMs {
		p.player.SetLoop(true).SetLoopRange(
			time.Duration(startMs)*time.Millisecond,
			time.Duration(endMs)*time.Millisecond,
		)
	} else {
		p.player.SetLoop(false)
	}
}

func (p *audioPlayer) Looping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.looping
}

// Snapshot returns current (positionMs, durationMs, playing) cleanly for View().
func (p *audioPlayer) Snapshot() (int64, int64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.player != nil {
		p.playing = p.player.Playing()
		if p.playing {
			p.positionMs = p.player.Position().Milliseconds()
		}
		if d := p.player.Duration(); d > 0 {
			p.durationMs = d.Milliseconds()
		}
	}
	return p.positionMs, p.durationMs, p.playing
}

func (p *audioPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeLocked()
}

func (p *audioPlayer) closeLocked() {
	p.stopTickerLocked()
	if p.player != nil {
		p.player.Close()
		p.player = nil
	}
	p.playing = false
	p.path = ""
}

func (p *audioPlayer) startTickerLocked() {
	if p.stopTick != nil || p.onTick == nil {
		return
	}
	ch := make(chan struct{})
	p.stopTick = ch
	onTick := p.onTick
	go func() {
		tk := time.NewTicker(60 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-ch:
				return
			case <-tk.C:
				p.mu.Lock()
				stillPlaying := p.player != nil && p.player.Playing()
				if stillPlaying {
					p.positionMs = p.player.Position().Milliseconds()
				} else {
					p.playing = false
					if p.stopTick == ch {
						p.stopTick = nil
					}
					p.mu.Unlock()
					onTick()
					return
				}
				p.mu.Unlock()
				onTick()
			}
		}
	}()
}

func (p *audioPlayer) stopTickerLocked() {
	if p.stopTick != nil {
		close(p.stopTick)
		p.stopTick = nil
	}
}
