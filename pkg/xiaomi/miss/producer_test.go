package miss

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/crypto"
	"github.com/pion/rtp"
)

func hlc7TestAVCC(nalus ...[]byte) []byte {
	var packet []byte
	for _, nalu := range nalus {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(len(nalu)))
		packet = append(packet, header[:]...)
		packet = append(packet, nalu...)
	}
	return packet
}

func hlc7TestAnnexB(nalu []byte) []byte {
	return append([]byte{0, 0, 0, 1}, nalu...)
}

func hlc7SampleParameterSets(t *testing.T) (vps, sps, pps []byte) {
	t.Helper()
	var err error
	vps, err = base64.StdEncoding.DecodeString("QAEMAf//AWAAAAMAAAMAAAMAAAMAlqwJ")
	if err != nil { t.Fatal(err) }
	sps, err = base64.StdEncoding.DecodeString("QgEBAWAAAAMAAAMAAAMAAAMAlqABciAGifJja5JMmuWcAgAAB9IAAJxoEA==")
	if err != nil { t.Fatal(err) }
	pps, err = base64.StdEncoding.DecodeString("RAHgdrAmQA==")
	if err != nil { t.Fatal(err) }
	return
}

func TestHLC7ReadAVCCParamsCollectsSplitRealCameraParameterSets(t *testing.T) {
	vpsWant, spsWant, ppsWant := hlc7SampleParameterSets(t)
	var vps, sps, pps []byte
	vps, sps, pps = hlc7ReadAVCCParams(hlc7TestAVCC(vpsWant), vps, sps, pps)
	vps, sps, pps = hlc7ReadAVCCParams(hlc7TestAVCC(spsWant), vps, sps, pps)
	vps, sps, pps = hlc7ReadAVCCParams(hlc7TestAVCC(ppsWant), vps, sps, pps)
	if !bytes.Equal(vps, vpsWant) || !bytes.Equal(sps, spsWant) || !bytes.Equal(pps, ppsWant) {
		t.Fatalf("split parameter sets did not round-trip: VPS=%x SPS=%x PPS=%x", vps, sps, pps)
	}
	parsed := h265.DecodeSPS(sps)
	if parsed == nil { t.Fatal("uploaded HLC7 sample SPS did not decode") }
	// Upstream v1.11.0 SPS.Size() applies conformance-window cropping (1672 coded -> 1666 cropped).
	if w, h := parsed.Size(); w != 2960 || h != 1666 {
		t.Fatalf("unexpected SPS size: %dx%d, want 2960x1666", w, h)
	}
}

func TestHLC7ReadAVCCParamsDoesNotMixParameterSetGenerations(t *testing.T) {
	vps0, sps0, pps0 := hlc7SampleParameterSets(t)
	vps, sps, pps := hlc7ReadAVCCParams(hlc7TestAVCC(vps0, sps0, pps0), nil, nil, nil)
	if len(vps) == 0 || len(sps) == 0 || len(pps) == 0 { t.Fatal("initial parameter-set generation incomplete") }

	vps1 := append([]byte(nil), vps0...)
	vps1[len(vps1)-1] ^= 1
	vps, sps, pps = hlc7ReadAVCCParams(hlc7TestAVCC(vps1), vps, sps, pps)
	if !bytes.Equal(vps, vps1) || len(sps) != 0 || len(pps) != 0 {
		t.Fatal("changed VPS must invalidate previously collected SPS/PPS")
	}

	sps1 := append([]byte(nil), sps0...)
	sps1[len(sps1)-1] ^= 1
	vps, sps, pps = hlc7ReadAVCCParams(hlc7TestAVCC(sps1), vps, sps, pps)
	if !bytes.Equal(sps, sps1) || len(pps) != 0 {
		t.Fatal("changed SPS must invalidate previously collected PPS")
	}

	vps, sps, pps = hlc7ReadAVCCParams(hlc7TestAVCC(pps0), vps, sps, pps)
	if !bytes.Equal(vps, vps1) || !bytes.Equal(sps, sps1) || !bytes.Equal(pps, pps0) {
		t.Fatal("new parameter-set generation was not collected consistently")
	}
}

func TestHLC7JoinAVCCRoundTripsParameterSets(t *testing.T) {
	vps, sps, pps := hlc7SampleParameterSets(t)
	joined := hlc7JoinAVCC(vps, sps, pps)
	codec := h265.AVCCToCodec(joined)
	gotVPS, gotSPS, gotPPS := h265.GetParameterSet(codec.FmtpLine)
	if !bytes.Equal(gotVPS, vps) || !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatal("HLC7 AVCC parameter-set join did not round-trip")
	}
}

func TestHLC7ReadAVCCParamsIgnoresMalformedAndNonParameterNALUs(t *testing.T) {
	nonParameter := hlc7TestAVCC([]byte{0x02, 0x01, 0xaa})
	malformed := []byte{0, 0, 0, 1, 0x40}
	vps, sps, pps := hlc7ReadAVCCParams(nonParameter, nil, nil, nil)
	vps, sps, pps = hlc7ReadAVCCParams(malformed, vps, sps, pps)
	if len(vps)+len(sps)+len(pps) != 0 {
		t.Fatalf("unexpected parameter sets: VPS=%x SPS=%x PPS=%x", vps, sps, pps)
	}
}

func TestHLC7SDFallbackSPSResolutionCanBeDecoded(t *testing.T) {
	sps, err := base64.StdEncoding.DecodeString("QgEBIUAAAAMAkAAAAwAAAwCWoAUCAWlnpbkShc1AQIC4QAAAAwBAAAAFFEn/eEAOpgAV+V8IBBA=")
	if err != nil { t.Fatal(err) }
	parsed := h265.DecodeSPS(sps)
	if parsed == nil { t.Fatal("known-good SD SPS did not decode") }
	if w, h := parsed.Size(); w != 640 || h != 360 {
		t.Fatalf("unexpected SD SPS resolution: %dx%d", w, h)
	}
}

type hlc7ProbePacket struct {
	codecID uint32
	payload []byte
}

type hlc7ProbeConn struct {
	key     []byte
	packets []hlc7ProbePacket
	index   int
}

func (c *hlc7ProbeConn) Protocol() string { return "test" }
func (c *hlc7ProbeConn) Version() string { return "test" }
func (c *hlc7ProbeConn) ReadCommand() (uint32, []byte, error) { return 0, nil, io.EOF }
func (c *hlc7ProbeConn) WriteCommand(uint32, []byte) error { return nil }
func (c *hlc7ProbeConn) WritePacket([]byte, []byte) error { return nil }
func (c *hlc7ProbeConn) RemoteAddr() net.Addr { return hlc7TestAddr("probe") }
func (c *hlc7ProbeConn) SetDeadline(time.Time) error { return nil }
func (c *hlc7ProbeConn) Close() error { return nil }
func (c *hlc7ProbeConn) ReadPacket() ([]byte, []byte, error) {
	if c.index >= len(c.packets) { return nil, nil, io.EOF }
	packet := c.packets[c.index]
	c.index++
	header := make([]byte, hdrSize)
	binary.LittleEndian.PutUint32(header[4:], packet.codecID)
	payload, err := crypto.Encode(packet.payload, c.key)
	return header, payload, err
}

type hlc7TestAddr string
func (a hlc7TestAddr) Network() string { return "test" }
func (a hlc7TestAddr) String() string { return string(a) }

func TestProbePrefersHDAfterSDParameterSets(t *testing.T) {
	vps, hdSPS, pps := hlc7SampleParameterSets(t)
	sdSPS, err := base64.StdEncoding.DecodeString("QgEBIUAAAAMAkAAAAwAAAwCWoAUCAWlnpbkShc1AQIC4QAAAAwBAAAAFFEn/eEAOpgAV+V8IBBA=")
	if err != nil { t.Fatal(err) }

	key := bytes.Repeat([]byte{0x5A}, 32)
	conn := &hlc7ProbeConn{key: key, packets: []hlc7ProbePacket{
		{codecH265, hlc7TestAnnexB(vps)},
		{codecH265, hlc7TestAnnexB(sdSPS)},
		{codecH265, hlc7TestAnnexB(pps)},
		{codecH265, hlc7TestAnnexB(vps)},
		{codecH265, hlc7TestAnnexB(hdSPS)},
		{codecH265, hlc7TestAnnexB(pps)},
	}}
	client := &Client{Conn: conn, key: key, model: "isa.camera.hlc7"}
	medias, err := probe(client, false, true)
	if err != nil { t.Fatal(err) }
	if len(medias) == 0 || len(medias[0].Codecs) == 0 { t.Fatal("probe returned no video codec") }
	gotVPS, gotSPS, gotPPS := h265.GetParameterSet(medias[0].Codecs[0].FmtpLine)
	if !bytes.Equal(gotVPS, vps) || !bytes.Equal(gotSPS, hdSPS) || !bytes.Equal(gotPPS, pps) {
		t.Fatal("probe did not select the complete HD parameter-set triplet")
	}
}

type hlc7CommandConn struct {
	Conn
	commands chan []byte
	done chan struct{}
	count int
}
func (c *hlc7CommandConn) ReadCommand() (uint32, []byte, error) {
	data, ok := <-c.commands
	if !ok { close(c.done); return 0, nil, io.EOF }
	c.count++
	return 0, data, nil
}

func TestStartCommandLoopDrainsCommands(t *testing.T) {
	conn := &hlc7CommandConn{commands: make(chan []byte, 3), done: make(chan struct{})}
	client := &Client{Conn: conn}
	client.startCommandLoop()
	conn.commands <- []byte("one")
	conn.commands <- []byte("two")
	conn.commands <- []byte("three")
	close(conn.commands)
	select {
	case <-conn.done:
	case <-time.After(time.Second):
		t.Fatal("command reader did not stop after the command stream closed")
	}
	if conn.count != 3 { t.Fatalf("drained %d commands, want 3", conn.count) }
}

type backchannelRecordConn struct {
	mu          sync.Mutex
	key         []byte
	commands    []uint32
	audioCodecs []uint32
	audioBytes  int
}

func (c *backchannelRecordConn) Protocol() string                      { return "cs2+tcp" }
func (c *backchannelRecordConn) Version() string                       { return "CS2" }
func (c *backchannelRecordConn) ReadCommand() (uint32, []byte, error)  { return 0, nil, io.EOF }
func (c *backchannelRecordConn) ReadPacket() ([]byte, []byte, error)   { return nil, nil, io.EOF }
func (c *backchannelRecordConn) RemoteAddr() net.Addr                  { return hlc7TestAddr("192.168.31.100:19525") }
func (c *backchannelRecordConn) SetDeadline(time.Time) error           { return nil }
func (c *backchannelRecordConn) Close() error                          { return nil }
func (c *backchannelRecordConn) WriteCommand(cmd uint32, data []byte) error {
	if cmd != cmdEncoded {
		return nil
	}
	plain, err := crypto.Decode(data, c.key)
	if err != nil {
		return err
	}
	if len(plain) >= 4 {
		c.mu.Lock()
		c.commands = append(c.commands, binary.BigEndian.Uint32(plain[:4]))
		c.mu.Unlock()
	}
	return nil
}

func (c *backchannelRecordConn) WritePacket(hdr, payload []byte) error {
	plain, err := crypto.Decode(payload, c.key)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.audioCodecs = append(c.audioCodecs, binary.LittleEndian.Uint32(hdr[4:]))
	c.audioBytes += len(plain)
	c.mu.Unlock()
	return nil
}

func (c *backchannelRecordConn) snapshotCommands() []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.commands)
}

func (c *backchannelRecordConn) snapshotAudioBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.audioBytes
}

func TestBackchannelStopUnusedTracksReleasesSpeaker(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	conn := &backchannelRecordConn{key: key}
	client := &Client{Conn: conn, key: key, model: "xiaomi.camera.082ac1", speakerDelay: 0}
	videoCodec := &core.Codec{Name: core.CodecH265, ClockRate: 90000}
	opusCodec := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: 2}
	videoMedia := &core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{videoCodec}}
	talkMedia := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{opusCodec}}

	p := &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "xiaomi/miss",
			Medias:     []*core.Media{videoMedia, talkMedia},
			Transport:  client,
		},
		client: client,
	}

	videoTrack, err := p.GetTrack(videoMedia, videoCodec)
	if err != nil {
		t.Fatal(err)
	}
	viewer := core.NewSender(videoMedia, videoCodec).WithParent(videoTrack)
	defer viewer.Close()

	// Session 1: attach microphone, send audio, then hang up while video stays open.
	mic1 := core.NewReceiver(&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly}, opusCodec)
	if err := p.AddTrack(talkMedia, opusCodec, mic1); err != nil {
		t.Fatal(err)
	}
	if want := []uint32{cmdSpeakerStartReq}; !slices.Equal(conn.snapshotCommands(), want) {
		t.Fatalf("commands after start = %x, want %x", conn.snapshotCommands(), want)
	}

	payload := []byte{0x78, 0x01, 0x02, 0x03, 0x04}
	mic1.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 1}, Payload: payload})

	deadline := time.Now().Add(time.Second)
	for conn.snapshotAudioBytes() < len(payload) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := conn.snapshotAudioBytes(); got != len(payload) {
		t.Fatalf("audio bytes = %d, want %d", got, len(payload))
	}

	mic1.Close()
	p.StopUnusedTracks()
	p.StopUnusedTracks() // idempotent when already stopped

	if want := []uint32{cmdSpeakerStartReq, cmdSpeakerStop}; !slices.Equal(conn.snapshotCommands(), want) {
		t.Fatalf("commands after hangup = %x, want %x", conn.snapshotCommands(), want)
	}
	p.trackMu.Lock()
	remaining := len(p.Senders)
	p.trackMu.Unlock()
	if remaining != 0 {
		t.Fatalf("Senders remaining = %d, want 0", remaining)
	}

	// Session 2: start talk again, then stop entire producer.
	mic2 := core.NewReceiver(&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly}, opusCodec)
	if err := p.AddTrack(talkMedia, opusCodec, mic2); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	wantAll := []uint32{cmdSpeakerStartReq, cmdSpeakerStop, cmdSpeakerStartReq, cmdSpeakerStop, cmdVideoStop}
	if got := conn.snapshotCommands(); !slices.Equal(got, wantAll) {
		t.Fatalf("final command sequence = %x, want %x", got, wantAll)
	}
}

func TestBackchannelConcurrentMarshalAndStopUnused(t *testing.T) {
	key := bytes.Repeat([]byte{0x33}, 32)
	conn := &backchannelRecordConn{key: key}
	client := &Client{Conn: conn, key: key, model: "isa.camera.hlc7", speakerDelay: 0}
	pcmaCodec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000}
	talkMedia := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{pcmaCodec}}
	p := &Producer{
		Connection: core.Connection{ID: core.NewID(), FormatName: "xiaomi/miss", Medias: []*core.Media{talkMedia}, Transport: client},
		client:     client,
	}

	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				if _, err := json.Marshal(p); err != nil {
					t.Error(err)
					return
				}
			}
		}
	}()

	frame := bytes.Repeat([]byte{0x55}, 320)
	for i := 0; i < 20; i++ {
		mic := core.NewReceiver(&core.Media{Kind: core.KindAudio, Direction: core.DirectionRecvonly}, pcmaCodec)
		if err := p.AddTrack(talkMedia, pcmaCodec, mic); err != nil {
			t.Fatal(err)
		}
		mic.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(i)}, Payload: frame})
		mic.Close()
		p.StopUnusedTracks()
	}
	close(done)
	wg.Wait()
	_ = p.Stop()
}
