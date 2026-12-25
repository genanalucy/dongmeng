package historycrypto

import (
	"bufio"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"

	"github.com/google/uuid"
)

// Recording file format: a random salt followed by sealed chunks.
//
//	salt[16] || GCM(chunk 0) || GCM(chunk 1) || ... || GCM(last chunk)
//
// Every chunk but the last holds exactly recordingChunkBytes of plaintext. The
// key is unique to the file (salt, user, recording and key version are HKDF
// input), so the nonce can be the chunk number plus a last-chunk flag. Moving a
// chunk within or between files, dropping chunks from the end, or appending
// data therefore fails authentication.
const (
	recordingChunkBytes    = 64 << 10
	recordingSaltBytes     = 16
	recordingInfoPrefix    = "dngmeng.cloud-api.history.recording.v1"
	recordingMACInfoPrefix = "dngmeng.cloud-api.history.recording-mac.v1"
)

// RecordingMAC returns a keyed digest that recognises the same audio uploaded
// twice by one user without storing a plain fingerprint of it. It does not
// depend on the key version, so it stays comparable after rotation.
func (c *Cipher) RecordingMAC(userID uuid.UUID) (hash.Hash, error) {
	key, err := c.derive(append([]byte(recordingMACInfoPrefix), userID[:]...))
	if err != nil {
		return nil, err
	}
	return hmac.New(sha256.New, key), nil
}

func (c *Cipher) recordingAEAD(userID, id uuid.UUID, version int, salt []byte) (cipher.AEAD, error) {
	info := make([]byte, 0, len(recordingInfoPrefix)+16*2+4+recordingSaltBytes)
	info = append(info, recordingInfoPrefix...)
	info = append(info, userID[:]...)
	info = append(info, id[:]...)
	info = binary.BigEndian.AppendUint32(info, uint32(version))
	info = append(info, salt...)
	key, err := c.derive(info)
	if err != nil {
		return nil, err
	}
	return newGCM(key)
}

func recordingNonce(chunk uint64, last bool) []byte {
	nonce := binary.BigEndian.AppendUint64(make([]byte, 0, nonceSizeBytes), chunk)
	nonce = append(nonce, 0, 0, 0, 0)
	if last {
		nonce[nonceSizeBytes-1] = 1
	}
	return nonce
}

type recordingSealer struct {
	out    io.Writer
	aead   cipher.AEAD
	buffer []byte
	sealed []byte
	chunk  uint64
	err    error
}

// SealRecording returns a writer that encrypts audio to out under the current
// key version, holding one chunk in memory. Close writes the final chunk and
// must succeed for the file to be readable; it does not close out.
func (c *Cipher) SealRecording(out io.Writer, userID, id uuid.UUID) (io.WriteCloser, error) {
	salt := make([]byte, recordingSaltBytes)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("%w: salt generation failed", ErrCrypto)
	}
	aead, err := c.recordingAEAD(userID, id, c.version, salt)
	if err != nil {
		return nil, err
	}
	if _, err := out.Write(salt); err != nil {
		return nil, err
	}
	return &recordingSealer{out: out, aead: aead, buffer: make([]byte, 0, recordingChunkBytes)}, nil
}

func (s *recordingSealer) Write(data []byte) (int, error) {
	written := 0
	for len(data) > 0 {
		if s.err != nil {
			return written, s.err
		}
		// A full chunk is sealed only once more data proves it is not the last.
		if len(s.buffer) == recordingChunkBytes {
			if s.err = s.seal(false); s.err != nil {
				return written, s.err
			}
		}
		count := min(recordingChunkBytes-len(s.buffer), len(data))
		s.buffer = append(s.buffer, data[:count]...)
		data = data[count:]
		written += count
	}
	return written, s.err
}

func (s *recordingSealer) Close() error {
	if s.err != nil {
		return s.err
	}
	err := s.seal(true)
	s.err = errors.New("recording sealer is closed")
	return err
}

func (s *recordingSealer) seal(last bool) error {
	s.sealed = s.aead.Seal(s.sealed[:0], recordingNonce(s.chunk, last), s.buffer, nil)
	s.buffer = s.buffer[:0]
	s.chunk++
	_, err := s.out.Write(s.sealed)
	return err
}

type recordingOpener struct {
	in     *bufio.Reader
	aead   cipher.AEAD
	sealed []byte
	plain  []byte
	chunk  uint64
	err    error
}

// OpenRecording returns a reader over the audio sealed for this user and
// recording under keyVersion. Only authenticated bytes are returned, and io.EOF
// only after the final chunk authenticated; any other damage is ErrCrypto.
func (c *Cipher) OpenRecording(in io.Reader, userID, id uuid.UUID, keyVersion int) (io.Reader, error) {
	if keyVersion < 1 {
		return nil, fmt.Errorf("%w: key version must be positive", ErrCrypto)
	}
	salt := make([]byte, recordingSaltBytes)
	if _, err := io.ReadFull(in, salt); err != nil {
		return nil, fmt.Errorf("%w: recording header is unreadable", ErrCrypto)
	}
	aead, err := c.recordingAEAD(userID, id, keyVersion, salt)
	if err != nil {
		return nil, err
	}
	return &recordingOpener{in: bufio.NewReader(in), aead: aead, sealed: make([]byte, recordingChunkBytes+gcmTagSizeBytes)}, nil
}

func (o *recordingOpener) Read(out []byte) (int, error) {
	if len(out) == 0 {
		return 0, nil
	}
	for len(o.plain) == 0 {
		if o.err != nil {
			return 0, o.err
		}
		o.open()
	}
	count := copy(out, o.plain)
	o.plain = o.plain[count:]
	return count, nil
}

// open authenticates the next chunk into plain and sets err once there is
// nothing further to read.
func (o *recordingOpener) open() {
	count, err := io.ReadFull(o.in, o.sealed)
	last := err != nil
	switch {
	case err == nil:
		if _, peekErr := o.in.Peek(1); peekErr == io.EOF {
			last = true
		} else if peekErr != nil {
			o.err = peekErr
			return
		}
	case err != io.EOF && err != io.ErrUnexpectedEOF:
		o.err = err
		return
	}
	plain, err := o.aead.Open(o.sealed[:0], recordingNonce(o.chunk, last), o.sealed[:count], nil)
	if err != nil {
		o.err = fmt.Errorf("%w: recording authentication failed", ErrCrypto)
		return
	}
	o.plain = plain
	o.chunk++
	if last {
		o.err = io.EOF
	}
}
