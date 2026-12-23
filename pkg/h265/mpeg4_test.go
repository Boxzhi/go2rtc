package h265

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestDecodeConfigDropsMalformedInputSafely(t *testing.T) {
	for _, conf := range [][]byte{
		nil,
		{},
		make([]byte, 22),
		append(make([]byte, 23), 0, 1),
		append(append(make([]byte, 23), 0, 0, 1, 0, 2), 0x40),
	} {
		DecodeConfig(conf)
	}
}

func TestEncodeConfigRejectsInvalidNALUs(t *testing.T) {
	for _, nalus := range [][3][]byte{
		{},
		{{0x40}, {0x42, 1, 2, 3, 4}, {0x44}},
		{make([]byte, 0x10000), {0x42, 1, 2, 3, 4, 5}, {0x44}},
		{{0x40}, {0x42, 1, 2, 3, 4, 5}, make([]byte, 0x10000)},
	} {
		if got := EncodeConfig(nalus[0], nalus[1], nalus[2]); got != nil {
			t.Fatalf("EncodeConfig(nalus[0], nalus[1], nalus[2]) = %v, want nil", got)
		}
	}
}

func TestEncodeDecodeConfig(t *testing.T) {
	vps := []byte{0x40, 1, 2}
	sps := []byte{0x42, 1, 2, 3, 4, 5}
	pps := []byte{0x44, 1}

	profile, gotVPS, gotSPS, gotPPS := DecodeConfig(EncodeConfig(vps, sps, pps))
	if want, got := sps[3:6], profile; !bytes.Equal(got, want) {
		t.Fatalf("profile = %x, want %x", got, want)
	}
	if !bytes.Equal(vps, gotVPS) {
		t.Fatalf("bytes.Equal(vps, gotVPS) = false, want true")
	}
	if !bytes.Equal(sps, gotSPS) {
		t.Fatalf("bytes.Equal(sps, gotSPS) = false, want true")
	}
	if !bytes.Equal(pps, gotPPS) {
		t.Fatalf("bytes.Equal(pps, gotPPS) = false, want true")
	}
}

func TestEncodeConfigUsesFullNALULengths(t *testing.T) {
	vps := make([]byte, 0xFFFF)
	sps := make([]byte, 0xFFFF)
	pps := make([]byte, 0xFFFF)
	sps[0] = 0x42

	conf := EncodeConfig(vps, sps, pps)
	if got := len(conf); got != 23+5+len(vps)+5+len(sps)+5+len(pps) {
		t.Fatalf("len(conf) = %v, want %v", got, 23+5+len(vps)+5+len(sps)+5+len(pps))
	}
	_, gotVPS, gotSPS, gotPPS := DecodeConfig(conf)
	if got := len(gotVPS); got != len(vps) {
		t.Fatalf("len(gotVPS) = %v, want %v", got, len(vps))
	}
	if got := len(gotSPS); got != len(sps) {
		t.Fatalf("len(gotSPS) = %v, want %v", got, len(sps))
	}
	if got := len(gotPPS); got != len(pps) {
		t.Fatalf("len(gotPPS) = %v, want %v", got, len(pps))
	}
}

func testParameterSets(t *testing.T) (vps, sps, pps []byte) {
	t.Helper()
	var err error
	vps, err = hex.DecodeString("40010c01ffff01600000030000030000030000030096ac09")
	if err != nil { t.Fatal(err) }
	sps, err = hex.DecodeString("42010101600000030000030000030000030096a00172200689f2636b924c9ae59c02000007d200009c6810")
	if err != nil { t.Fatal(err) }
	pps, err = hex.DecodeString("4401e076b02640")
	if err != nil { t.Fatal(err) }
	return
}

func assertArrayCompleteness(t *testing.T, conf []byte, complete bool) {
	t.Helper()
	offset := 23
	for _, naluType := range []byte{NALUTypeVPS, NALUTypeSPS, NALUTypePPS} {
		if len(conf)-offset < 5 { t.Fatalf("truncated hvcC array at %d", offset) }
		header := conf[offset]
		if got := header&0x80 != 0; got != complete { t.Fatalf("array completeness for NALU %d = %v, want %v", naluType, got, complete) }
		if got := header&0x3F; got != naluType { t.Fatalf("array NALU type = %d, want %d", got, naluType) }
		count := int(conf[offset+1])<<8 | int(conf[offset+2])
		if count != 1 { t.Fatalf("array NALU count = %d, want 1", count) }
		size := int(conf[offset+3])<<8 | int(conf[offset+4])
		if size < 2 || offset+5+size > len(conf) { t.Fatalf("invalid NALU size %d", size) }
		offset += 5+size
	}
	if offset != len(conf) { t.Fatalf("unexpected trailing hvcC bytes: %d", len(conf)-offset) }
}

func TestEncodeConfigHVC1MarksParameterSetArraysComplete(t *testing.T) {
	vps, sps, pps := testParameterSets(t)
	assertArrayCompleteness(t, EncodeConfigHVC1(vps, sps, pps), true)
}

func TestEncodeConfigKeepsHEV1ParameterSetArraysIncomplete(t *testing.T) {
	vps, sps, pps := testParameterSets(t)
	assertArrayCompleteness(t, EncodeConfig(vps, sps, pps), false)
}

func TestEncodeConfigHVC1RejectsInvalidNALUs(t *testing.T) {
	for _, nalus := range [][3][]byte{
		{},
		{{0x40}, {0x42, 1, 2, 3, 4}, {0x44}},
		{make([]byte, 0x10000), {0x42, 1, 2, 3, 4, 5}, {0x44}},
	} {
		if got := EncodeConfigHVC1(nalus[0], nalus[1], nalus[2]); got != nil {
			t.Fatalf("EncodeConfigHVC1 = %v, want nil", got)
		}
	}
}
