// corelib/audioconv/m4a.go — Minimal ISOBMFF M4A/MP4 AAC-LC to WAV converter.
//
// Parses standard (non-fragmented) MP4/M4A box tables (moov/trak/mdia/minf/stbl)
// to extract the AAC-LC AudioSpecificConfig (esds) and sample payload slices
// (stsd/stsz/stsc/stco|co64), then decodes each access unit with the pure Go
// decoder from github.com/unitedrhino/audio/aac. Zero external dependencies.
package audioconv

import (
	"encoding/binary"
	"fmt"

	"github.com/unitedrhino/audio/aac"
)

const maxM4ASamples = 10 * 60 * 50 // ~10 min at ~47 AAC frames/sec (48kHz/1024), generous upper bound

type m4aBox struct {
	typ     string
	payload []byte
}

func readM4ABoxes(data []byte) ([]m4aBox, error) {
	var boxes []m4aBox
	for pos := 0; pos < len(data); {
		if len(data)-pos < 8 {
			return nil, fmt.Errorf("audioconv: truncated MP4 box header at offset %d", pos)
		}
		size32 := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := string(data[pos+4 : pos+8])
		hdrLen := 8
		var boxSize uint64
		switch size32 {
		case 0:
			// Box extends to end of buffer/parent.
			boxSize = uint64(len(data) - pos)
		case 1:
			if len(data)-pos < 16 {
				return nil, fmt.Errorf("audioconv: truncated MP4 largesize header for %q", typ)
			}
			boxSize = binary.BigEndian.Uint64(data[pos+8 : pos+16])
			hdrLen = 16
		default:
			boxSize = uint64(size32)
		}
		if boxSize < uint64(hdrLen) || boxSize > uint64(len(data)-pos) {
			return nil, fmt.Errorf("audioconv: invalid MP4 box %q size %d at offset %d", typ, boxSize, pos)
		}
		end := pos + int(boxSize)
		boxes = append(boxes, m4aBox{
			typ:     typ,
			payload: data[pos+hdrLen : end],
		})
		pos = end
	}
	return boxes, nil
}

func findM4ABox(boxes []m4aBox, typ string) (m4aBox, bool) {
	for _, b := range boxes {
		if b.typ == typ {
			return b, true
		}
	}
	return m4aBox{}, false
}

type stscEntry struct {
	firstChunk      uint32
	samplesPerChunk uint32
}

type m4aAudioTrack struct {
	asc          []byte
	sampleSizes  []uint32
	chunkOffsets []uint64
	stsc         []stscEntry
}

func extractM4AAudioTrack(data []byte) (m4aAudioTrack, error) {
	topBoxes, err := readM4ABoxes(data)
	if err != nil {
		return m4aAudioTrack{}, err
	}
	moov, ok := findM4ABox(topBoxes, "moov")
	if !ok {
		return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 moov box not found")
	}
	moovChildren, err := readM4ABoxes(moov.payload)
	if err != nil {
		return m4aAudioTrack{}, err
	}

	var foundAnyAudio bool
	for _, child := range moovChildren {
		if child.typ != "trak" {
			continue
		}
		trakChildren, err := readM4ABoxes(child.payload)
		if err != nil {
			continue
		}
		mdia, ok := findM4ABox(trakChildren, "mdia")
		if !ok {
			continue
		}
		mdiaChildren, err := readM4ABoxes(mdia.payload)
		if err != nil {
			continue
		}
		hdlr, ok := findM4ABox(mdiaChildren, "hdlr")
		if !ok || len(hdlr.payload) < 12 || string(hdlr.payload[8:12]) != "soun" {
			continue
		}
		foundAnyAudio = true

		minf, ok := findM4ABox(mdiaChildren, "minf")
		if !ok {
			continue
		}
		minfChildren, err := readM4ABoxes(minf.payload)
		if err != nil {
			continue
		}
		stbl, ok := findM4ABox(minfChildren, "stbl")
		if !ok {
			continue
		}
		track, err := parseM4ASTBL(stbl.payload)
		if err != nil {
			return m4aAudioTrack{}, err
		}
		return track, nil
	}
	if foundAnyAudio {
		return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 audio track is missing sample table")
	}
	return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 contains no audio track")
}

func parseM4ASTBL(stblPayload []byte) (m4aAudioTrack, error) {
	boxes, err := readM4ABoxes(stblPayload)
	if err != nil {
		return m4aAudioTrack{}, err
	}
	stsd, ok := findM4ABox(boxes, "stsd")
	if !ok {
		return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 stsd box not found")
	}
	asc, err := parseM4AASCFromSTSD(stsd.payload)
	if err != nil {
		return m4aAudioTrack{}, err
	}

	stsz, ok := findM4ABox(boxes, "stsz")
	if !ok {
		return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 stsz box not found")
	}
	sampleSizes, err := parseM4ASTSZ(stsz.payload)
	if err != nil {
		return m4aAudioTrack{}, err
	}

	stscBox, ok := findM4ABox(boxes, "stsc")
	if !ok {
		return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 stsc box not found")
	}
	stsc, err := parseM4ASTSC(stscBox.payload)
	if err != nil {
		return m4aAudioTrack{}, err
	}

	var chunkOffsets []uint64
	if stco, ok := findM4ABox(boxes, "stco"); ok {
		chunkOffsets, err = parseM4ASTCO(stco.payload)
	} else if co64, ok := findM4ABox(boxes, "co64"); ok {
		chunkOffsets, err = parseM4ACO64(co64.payload)
	} else {
		return m4aAudioTrack{}, fmt.Errorf("audioconv: MP4 stco/co64 box not found")
	}
	if err != nil {
		return m4aAudioTrack{}, err
	}

	return m4aAudioTrack{
		asc:          asc,
		sampleSizes:  sampleSizes,
		chunkOffsets: chunkOffsets,
		stsc:         stsc,
	}, nil
}

func parseM4AASCFromSTSD(payload []byte) ([]byte, error) {
	if len(payload) < 8 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stsd box")
	}
	entryCount := binary.BigEndian.Uint32(payload[4:8])
	if entryCount == 0 {
		return nil, fmt.Errorf("audioconv: MP4 stsd has no entries")
	}
	entries, err := readM4ABoxes(payload[8:])
	if err != nil {
		return nil, err
	}
	mp4a, ok := findM4ABox(entries, "mp4a")
	if !ok {
		return nil, fmt.Errorf("audioconv: MP4 audio track is not mp4a/AAC")
	}
	// AudioSampleEntry fixed fields: 28 bytes (v0), +16 bytes (v1 QuickTime), +36 bytes (v2 QuickTime).
	if len(mp4a.payload) < 28 {
		return nil, fmt.Errorf("audioconv: truncated MP4 mp4a entry")
	}
	entryVersion := binary.BigEndian.Uint16(mp4a.payload[8:10])
	subOffset := 28
	switch entryVersion {
	case 0:
	case 1:
		subOffset = 44
	case 2:
		subOffset = 64
	default:
		return nil, fmt.Errorf("audioconv: unsupported MP4 mp4a entry version %d", entryVersion)
	}
	if len(mp4a.payload) < subOffset {
		return nil, fmt.Errorf("audioconv: truncated MP4 mp4a v%d entry", entryVersion)
	}
	subBoxes, err := readM4ABoxes(mp4a.payload[subOffset:])
	if err != nil {
		return nil, err
	}
	esds, ok := findM4ABox(subBoxes, "esds")
	if !ok || len(esds.payload) < 4 {
		return nil, fmt.Errorf("audioconv: MP4 mp4a missing esds box")
	}
	return parseESDSAudioSpecificConfig(esds.payload[4:])
}

// parseESDSAudioSpecificConfig locates tag 0x05 (DecoderSpecificInfo) inside
// an ISO/IEC 14496-1 ES_Descriptor -> DecoderConfigDescriptor -> DecoderSpecificInfo.
func parseESDSAudioSpecificConfig(data []byte) ([]byte, error) {
	pos := 0
	readDesc := func(buf []byte, p int) (tag byte, body []byte, next int, err error) {
		if p >= len(buf) {
			return 0, nil, 0, fmt.Errorf("audioconv: truncated esds descriptor")
		}
		tag = buf[p]
		p++
		var length int
		for i := 0; i < 4; i++ {
			if p >= len(buf) {
				return 0, nil, 0, fmt.Errorf("audioconv: truncated esds descriptor length")
			}
			b := buf[p]
			p++
			length = (length << 7) | int(b&0x7f)
			if b&0x80 == 0 {
				break
			}
		}
		if length < 0 || length > len(buf)-p {
			return 0, nil, 0, fmt.Errorf("audioconv: invalid esds descriptor length %d", length)
		}
		return tag, buf[p : p+length], p + length, nil
	}

	tag, esBody, _, err := readDesc(data, pos)
	if err != nil || tag != 0x03 || len(esBody) < 3 {
		return nil, fmt.Errorf("audioconv: invalid esds ES_Descriptor")
	}
	// ES_ID (2 bytes) + flags (1 byte)
	flags := esBody[2]
	p := 3
	if flags&0x80 != 0 { // streamDependenceFlag
		p += 2
	}
	if flags&0x40 != 0 { // URL_Flag
		if p >= len(esBody) {
			return nil, fmt.Errorf("audioconv: truncated esds URL length")
		}
		p += 1 + int(esBody[p])
	}
	if flags&0x20 != 0 { // OCRstreamFlag
		p += 2
	}
	if p >= len(esBody) {
		return nil, fmt.Errorf("audioconv: truncated esds ES_Descriptor")
	}

	tag, decCfgBody, _, err := readDesc(esBody, p)
	if err != nil || tag != 0x04 || len(decCfgBody) < 13 {
		return nil, fmt.Errorf("audioconv: invalid esds DecoderConfigDescriptor")
	}
	// DecoderConfigDescriptor fixed header is 13 bytes.
	tag, dsiBody, _, err := readDesc(decCfgBody, 13)
	if err != nil || tag != 0x05 || len(dsiBody) < 2 {
		return nil, fmt.Errorf("audioconv: invalid esds DecoderSpecificInfo")
	}
	return append([]byte(nil), dsiBody...), nil
}

func parseM4ASTSZ(payload []byte) ([]uint32, error) {
	if len(payload) < 12 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stsz box")
	}
	sampleSize := binary.BigEndian.Uint32(payload[4:8])
	sampleCount := binary.BigEndian.Uint32(payload[8:12])
	if sampleCount == 0 {
		return nil, fmt.Errorf("audioconv: MP4 stsz has zero samples")
	}
	if sampleCount > maxM4ASamples {
		return nil, fmt.Errorf("audioconv: MP4 sample count %d exceeds limit", sampleCount)
	}
	sizes := make([]uint32, sampleCount)
	if sampleSize != 0 {
		for i := range sizes {
			sizes[i] = sampleSize
		}
		return sizes, nil
	}
	if len(payload)-12 < int(sampleCount)*4 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stsz entries")
	}
	for i := range sizes {
		sizes[i] = binary.BigEndian.Uint32(payload[12+i*4 : 16+i*4])
	}
	return sizes, nil
}

func parseM4ASTSC(payload []byte) ([]stscEntry, error) {
	if len(payload) < 8 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stsc box")
	}
	entryCount := binary.BigEndian.Uint32(payload[4:8])
	if entryCount == 0 {
		return nil, fmt.Errorf("audioconv: MP4 stsc has no entries")
	}
	if uint64(len(payload)-8) < uint64(entryCount)*12 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stsc entries")
	}
	entries := make([]stscEntry, entryCount)
	for i := range entries {
		off := 8 + i*12
		entries[i] = stscEntry{
			firstChunk:      binary.BigEndian.Uint32(payload[off : off+4]),
			samplesPerChunk: binary.BigEndian.Uint32(payload[off+4 : off+8]),
		}
		if entries[i].firstChunk == 0 || entries[i].samplesPerChunk == 0 {
			return nil, fmt.Errorf("audioconv: invalid MP4 stsc entry")
		}
		if i == 0 && entries[i].firstChunk != 1 {
			return nil, fmt.Errorf("audioconv: invalid MP4 stsc firstChunk %d (want 1)", entries[i].firstChunk)
		}
		if i > 0 && entries[i].firstChunk <= entries[i-1].firstChunk {
			return nil, fmt.Errorf("audioconv: MP4 stsc entries are not strictly ordered")
		}
	}
	return entries, nil
}

func parseM4ASTCO(payload []byte) ([]uint64, error) {
	if len(payload) < 8 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stco box")
	}
	count := binary.BigEndian.Uint32(payload[4:8])
	if count == 0 {
		return nil, fmt.Errorf("audioconv: MP4 stco has no entries")
	}
	if uint64(len(payload)-8) < uint64(count)*4 {
		return nil, fmt.Errorf("audioconv: truncated MP4 stco entries")
	}
	offsets := make([]uint64, count)
	for i := range offsets {
		offsets[i] = uint64(binary.BigEndian.Uint32(payload[8+i*4 : 12+i*4]))
	}
	return offsets, nil
}

func parseM4ACO64(payload []byte) ([]uint64, error) {
	if len(payload) < 8 {
		return nil, fmt.Errorf("audioconv: truncated MP4 co64 box")
	}
	count := binary.BigEndian.Uint32(payload[4:8])
	if count == 0 {
		return nil, fmt.Errorf("audioconv: MP4 co64 has no entries")
	}
	if uint64(len(payload)-8) < uint64(count)*8 {
		return nil, fmt.Errorf("audioconv: truncated MP4 co64 entries")
	}
	offsets := make([]uint64, count)
	for i := range offsets {
		offsets[i] = binary.BigEndian.Uint64(payload[8+i*8 : 16+i*8])
	}
	return offsets, nil
}

func collectM4ASamples(data []byte, track m4aAudioTrack) ([][]byte, error) {
	dataLen := uint64(len(data))
	totalSamples := len(track.sampleSizes)
	samples := make([][]byte, 0, totalSamples)

	sampleIdx := 0
	stscIdx := 0
	for chunkIdx, chunkOffset := range track.chunkOffsets {
		chunkNum := uint32(chunkIdx + 1)
		for stscIdx+1 < len(track.stsc) && track.stsc[stscIdx+1].firstChunk <= chunkNum {
			stscIdx++
		}
		perChunk := int(track.stsc[stscIdx].samplesPerChunk)
		pos := chunkOffset
		for i := 0; i < perChunk && sampleIdx < totalSamples; i++ {
			sz := uint64(track.sampleSizes[sampleIdx])
			sampleIdx++
			if sz == 0 || pos > dataLen || sz > dataLen-pos {
				return nil, fmt.Errorf("audioconv: MP4 sample %d out of bounds (offset=%d size=%d len=%d)", sampleIdx-1, pos, sz, dataLen)
			}
			samples = append(samples, data[pos:pos+sz])
			pos += sz
		}
		if sampleIdx >= totalSamples {
			break
		}
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("audioconv: MP4 audio track contains no decodable samples")
	}
	return samples, nil
}

// m4aToWAV decodes standard (non-fragmented) M4A/MP4 AAC-LC audio data to
// 16kHz mono 16-bit WAV.
func m4aToWAV(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("audioconv: empty m4a data")
	}
	track, err := extractM4AAudioTrack(data)
	if err != nil {
		return nil, err
	}
	samples, err := collectM4ASamples(data, track)
	if err != nil {
		return nil, err
	}

	dec, err := aac.NewDecoder(track.asc)
	if err != nil {
		return nil, fmt.Errorf("audioconv: m4a aac decoder create failed: %w", err)
	}
	defer dec.Close()

	sampleRate := dec.SampleRate()
	channels := dec.Channels()
	frameBuf := make([]int16, dec.FrameSize()*channels)
	maxDecodedBytes := sampleRate * 2 * maxNativeAACDecodeSeconds

	var monoPCM []byte
	for _, au := range samples {
		n, err := dec.Decode(au, frameBuf)
		if err != nil {
			return nil, fmt.Errorf("audioconv: m4a aac decode failed: %w", err)
		}
		if n <= 0 {
			continue
		}
		monoPCM = appendMonoS16LE(monoPCM, frameBuf, n, channels)
		if len(monoPCM) > maxDecodedBytes {
			return nil, fmt.Errorf("audioconv: m4a decoded PCM too large")
		}
	}

	if len(monoPCM) == 0 {
		return nil, fmt.Errorf("audioconv: m4a decode produced empty PCM")
	}
	if sampleRate != TargetSampleRate {
		monoPCM = resampleS16(monoPCM, sampleRate, TargetSampleRate)
	}
	return pcmToWAV(monoPCM, TargetSampleRate, TargetChannels)
}
