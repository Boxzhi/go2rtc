package miss

import (
	"slices"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

func (p *Producer) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	p.trackMu.Lock()
	defer p.trackMu.Unlock()

	p.pruneDetachedSendersLocked()

	if !p.speakerActive {
		if err := p.client.StartSpeaker(); err != nil {
			return err
		}
		if p.client.speakerDelay > 0 {
			time.Sleep(p.client.speakerDelay)
		}
		p.speakerActive = true
	}

	sender := core.NewSender(media, track.Codec)

	switch track.Codec.Name {
	case core.CodecPCMA:
		var buf []byte

		var convert func([]byte) []byte
		if p.client.SpeakerCodec() == codecPCM {
			dst := &core.Codec{Name: core.CodecPCML, ClockRate: 8000}
			convert = transcode.Bytes(dst, track.Codec)
		}

		if convert != nil {
			sender.Handler = func(pkt *rtp.Packet) {
				buf = append(buf, convert(pkt.Payload)...)
				const size = 2 * 8000 * 0.040 // 16bit 40ms
				for len(buf) >= size {
					p.sendBytes.Add(size)
					_ = p.client.WriteAudio(codecPCM, buf[:size])
					buf = buf[size:]
				}
			}
		} else {
			sender.Handler = func(pkt *rtp.Packet) {
				buf = append(buf, pkt.Payload...)
				const size = 8000 * 0.040 // 8bit 40 ms
				for len(buf) >= size {
					p.sendBytes.Add(size)
					_ = p.client.WriteAudio(codecPCMA, buf[:size])
					buf = buf[size:]
				}
			}
		}
	case core.CodecOpus:
		if p.client.SpeakerCodec() == codecOPUS {
			var buf []byte
			sender.Handler = func(pkt *rtp.Packet) {
				if buf == nil {
					buf = pkt.Payload
				} else {
					// convert two 20ms to one 40ms
					buf = opus.JoinFrames(buf, pkt.Payload)
					p.sendBytes.Add(int64(len(buf)))
					_ = p.client.WriteAudio(codecOPUS, buf)
					buf = nil
				}
			}
		} else {
			sender.Handler = func(pkt *rtp.Packet) {
				p.sendBytes.Add(int64(len(pkt.Payload)))
				_ = p.client.WriteAudio(codecOPUS, pkt.Payload)
			}
		}
	}

	sender.HandleRTP(track)
	p.Senders = append(p.Senders, sender)
	return nil
}

// StopUnusedTracks closes detached backchannel senders and tells the camera to
// release its speaker channel when the last talk consumer disconnects while
// live video or server-side recording remains active.
func (p *Producer) StopUnusedTracks() {
	p.trackMu.Lock()
	defer p.trackMu.Unlock()

	p.pruneDetachedSendersLocked()
	if p.speakerActive && len(p.Senders) == 0 {
		p.speakerActive = false
		_ = p.client.StopSpeaker()
	}
}

func (p *Producer) stopAllSenders() {
	p.trackMu.Lock()
	senders := p.Senders
	p.Senders = nil
	wasActive := p.speakerActive
	p.speakerActive = false
	p.trackMu.Unlock()

	for _, sender := range senders {
		sender.Close()
		sender.Wait()
	}
	if wasActive {
		_ = p.client.StopSpeaker()
	}
}

// Caller holds p.trackMu.
func (p *Producer) pruneDetachedSendersLocked() {
	p.Senders = slices.DeleteFunc(p.Senders, func(sender *core.Sender) bool {
		if sender.HasParent() {
			return false
		}
		sender.Close()
		sender.Wait()
		return true
	})
}
