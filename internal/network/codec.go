package network

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"

	"github.com/fxamacker/cbor/v2"
)

// A Codec turns a byte stream into Msgs and back. Both codecs use the same
// field names (fxamacker/cbor reads the json struct tags).
type Codec interface {
	NewEncoder(w io.Writer) Encoder
	NewDecoder(r io.Reader) Decoder
}

type Encoder interface{ Encode(v any) error }
type Decoder interface{ Decode(v any) error }

var (
	// JSON is newline-delimited JSON, used over TCP.
	JSON Codec = jsonCodec{}
	// JSONStream is back-to-back JSON values with or without newlines: the
	// chess.json WebSocket subprotocol, where a browser sends one object per
	// frame and no newline.
	JSONStream Codec = jsonStreamCodec{}
	// CBOR is a stream of CBOR items: the chess.cbor WebSocket subprotocol.
	CBOR Codec = cborCodec{}
)

type jsonCodec struct{}

func (jsonCodec) NewEncoder(w io.Writer) Encoder { return json.NewEncoder(w) } // Encode appends '\n'

func (jsonCodec) NewDecoder(r io.Reader) Decoder {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 512), maxLine) // longer lines fail the scan and drop the peer
	return lineDecoder{sc}
}

type lineDecoder struct{ sc *bufio.Scanner }

func (d lineDecoder) Decode(v any) error {
	if !d.sc.Scan() {
		if err := d.sc.Err(); err != nil {
			return err
		}
		return io.EOF
	}
	return json.Unmarshal(d.sc.Bytes(), v)
}

type jsonStreamCodec struct{}

func (jsonStreamCodec) NewEncoder(w io.Writer) Encoder { return json.NewEncoder(w) }

func (jsonStreamCodec) NewDecoder(r io.Reader) Decoder {
	c := &capped{r: r}
	return cappedDecoder{c, json.NewDecoder(c)}
}

type cborCodec struct{}

// Untrusted input: cap container sizes and nesting well below the defaults.
var cborDec, _ = cbor.DecOptions{MaxArrayElements: 1024, MaxMapPairs: 64, MaxNestedLevels: 8}.DecMode()

func (cborCodec) NewEncoder(w io.Writer) Encoder { return cbor.NewEncoder(w) }

func (cborCodec) NewDecoder(r io.Reader) Decoder {
	c := &capped{r: r}
	return cappedDecoder{c, cborDec.NewDecoder(c)}
}

// capped fails a read once one message has consumed maxLine bytes, the same
// limit the JSON line reader enforces.
type capped struct {
	r    io.Reader
	left int
}

var errTooLong = errors.New("network: message too long")

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errTooLong
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= n
	return n, err
}

type cappedDecoder struct {
	c *capped
	d Decoder
}

func (d cappedDecoder) Decode(v any) error {
	d.c.left = maxLine // read-ahead counts against the next message: the limit is a little strict, never loose
	return d.d.Decode(v)
}
