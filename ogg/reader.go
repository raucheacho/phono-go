package ogg

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Reader relit les paquets Opus d'un fichier Ogg Opus mono — un vocal reçu,
// par exemple, pour le décoder en PCM avec le paquet voice.
type Reader struct {
	r       *bufio.Reader
	queue   [][]byte
	partial []byte
	headers int
	eos     bool
}

func NewReader(r io.Reader) (*Reader, error) {
	o := &Reader{r: bufio.NewReader(r)}

	head, err := o.next()
	if err != nil {
		return nil, fmt.Errorf("ogg: OpusHead: %w", err)
	}
	if len(head) < 19 || !bytes.Equal(head[:8], []byte("OpusHead")) {
		return nil, errors.New("ogg: not an Ogg Opus stream")
	}
	if head[9] != 1 {
		return nil, fmt.Errorf("ogg: %d channels, only mono is supported", head[9])
	}
	tags, err := o.next()
	if err != nil || !bytes.HasPrefix(tags, []byte("OpusTags")) {
		return nil, errors.New("ogg: missing OpusTags")
	}
	return o, nil
}

// ReadPacket renvoie le paquet Opus suivant, ou io.EOF.
func (o *Reader) ReadPacket() ([]byte, error) {
	return o.next()
}

func (o *Reader) next() ([]byte, error) {
	for len(o.queue) == 0 {
		if o.eos {
			return nil, io.EOF
		}
		if err := o.readPage(); err != nil {
			return nil, err
		}
	}
	p := o.queue[0]
	o.queue = o.queue[1:]
	return p, nil
}

func (o *Reader) readPage() error {
	var header [27]byte
	if _, err := io.ReadFull(o.r, header[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return io.EOF
		}
		return err
	}
	if !bytes.Equal(header[:4], []byte("OggS")) {
		return errors.New("ogg: bad capture pattern")
	}
	segments := make([]byte, header[26])
	if _, err := io.ReadFull(o.r, segments); err != nil {
		return err
	}
	size := 0
	for _, s := range segments {
		size += int(s)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(o.r, body); err != nil {
		return err
	}

	page := append(append(append([]byte{}, header[:]...), segments...), body...)
	want := binary.LittleEndian.Uint32(header[22:26])
	binary.LittleEndian.PutUint32(page[22:26], 0)
	if crc(page) != want {
		return errors.New("ogg: CRC mismatch")
	}

	offset := 0
	for _, s := range segments {
		o.partial = append(o.partial, body[offset:offset+int(s)]...)
		offset += int(s)
		if s < 255 {
			o.queue = append(o.queue, o.partial)
			o.partial = nil
		}
	}
	if header[5]&flagEOS != 0 {
		o.eos = true
	}
	return nil
}
