package historycrypto

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"
)

const sealedChunkBytes = recordingChunkBytes + gcmTagSizeBytes

func recordingCipher(t *testing.T, version int) *Cipher {
	t.Helper()
	cipher, err := NewCipher(randomAudio(t, MinRootKeyBytes), version)
	if err != nil {
		t.Fatal(err)
	}
	return cipher
}

func randomAudio(t *testing.T, size int) []byte {
	t.Helper()
	audio := make([]byte, size)
	if _, err := rand.Read(audio); err != nil {
		t.Fatal(err)
	}
	return audio
}

// sealAudio writes in uneven pieces, as a network body arrives.
func sealAudio(t *testing.T, cipher *Cipher, user, id uuid.UUID, audio []byte) []byte {
	t.Helper()
	var sealed bytes.Buffer
	writer, err := cipher.SealRecording(&sealed, user, id)
	if err != nil {
		t.Fatal(err)
	}
	for rest := audio; len(rest) > 0; {
		count := min(len(rest), 40_001)
		if _, err := writer.Write(rest[:count]); err != nil {
			t.Fatal(err)
		}
		rest = rest[count:]
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return sealed.Bytes()
}

func openAudio(cipher *Cipher, user, id uuid.UUID, version int, sealed []byte) ([]byte, error) {
	reader, err := cipher.OpenRecording(bytes.NewReader(sealed), user, id, version)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

func TestRecordingRoundTripAtChunkBoundaries(t *testing.T) {
	cipher, user, id := recordingCipher(t, 1), uuid.New(), uuid.New()
	for _, size := range []int{0, 1, recordingChunkBytes - 1, recordingChunkBytes, recordingChunkBytes + 1, 2 * recordingChunkBytes, 3*recordingChunkBytes + 17} {
		audio := randomAudio(t, size)
		sealed := sealAudio(t, cipher, user, id, audio)
		opened, err := openAudio(cipher, user, id, 1, sealed)
		if err != nil || !bytes.Equal(opened, audio) {
			t.Fatalf("size %d did not round trip: %v", size, err)
		}
		if size >= 16 && bytes.Contains(sealed, audio[:16]) {
			t.Fatalf("size %d left plaintext in the file", size)
		}
	}
}

func TestRecordingStaysReadableAfterKeyVersionRotation(t *testing.T) {
	root, user, id := randomAudio(t, MinRootKeyBytes), uuid.New(), uuid.New()
	old, _ := NewCipher(root, 1)
	rotated, _ := NewCipher(root, 2)
	audio := randomAudio(t, 100)
	sealed := sealAudio(t, old, user, id, audio)
	if opened, err := openAudio(rotated, user, id, 1, sealed); err != nil || !bytes.Equal(opened, audio) {
		t.Fatalf("old recording after rotation: %v", err)
	}
	oldMAC, _ := old.RecordingMAC(user)
	newMAC, _ := rotated.RecordingMAC(user)
	oldMAC.Write(audio)
	newMAC.Write(audio)
	if !bytes.Equal(oldMAC.Sum(nil), newMAC.Sum(nil)) {
		t.Fatal("a repeated upload would not be recognised after rotation")
	}
	otherMAC, _ := old.RecordingMAC(uuid.New())
	otherMAC.Write(audio)
	if bytes.Equal(oldMAC.Sum(nil), otherMAC.Sum(nil)) {
		t.Fatal("content digest is comparable between users")
	}
}

func TestRecordingDetectsDamage(t *testing.T) {
	cipher, user, id := recordingCipher(t, 1), uuid.New(), uuid.New()
	audio := randomAudio(t, 3*recordingChunkBytes+500)
	sealed := sealAudio(t, cipher, user, id, audio)
	twin := sealAudio(t, cipher, user, id, audio)
	chunk := func(file []byte, index int) []byte {
		start := recordingSaltBytes + index*sealedChunkBytes
		return file[start:min(start+sealedChunkBytes, len(file))]
	}
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	salt := sealed[:recordingSaltBytes]
	flipped := bytes.Clone(sealed)
	flipped[len(flipped)/2] ^= 1
	badSalt := bytes.Clone(sealed)
	badSalt[0] ^= 1

	for name, damaged := range map[string][]byte{
		"empty file":                  {},
		"salt only":                   salt,
		"flipped bit":                 flipped,
		"flipped salt":                badSalt,
		"truncated inside a chunk":    sealed[:len(sealed)-1],
		"truncated at chunk boundary": sealed[:recordingSaltBytes+3*sealedChunkBytes],
		"first chunk only":            sealed[:recordingSaltBytes+sealedChunkBytes],
		"trailing byte":               join(sealed, []byte{0}),
		"trailing chunk":              join(sealed, chunk(sealed, 3)),
		"chunks reordered":            join(salt, chunk(sealed, 1), chunk(sealed, 0), chunk(sealed, 2), chunk(sealed, 3)),
		"chunk repeated":              join(salt, chunk(sealed, 0), chunk(sealed, 0), chunk(sealed, 2), chunk(sealed, 3)),
		"chunk dropped":               join(salt, chunk(sealed, 0), chunk(sealed, 2), chunk(sealed, 3)),
		// Same user, id, audio and position: only the file's salt differs.
		"chunk from another file": join(salt, chunk(sealed, 0), chunk(twin, 1), chunk(sealed, 2), chunk(sealed, 3)),
	} {
		opened, err := openAudio(cipher, user, id, 1, damaged)
		if !errors.Is(err, ErrCrypto) {
			t.Errorf("%s: error = %v, want ErrCrypto", name, err)
		}
		if !bytes.HasPrefix(audio, opened) {
			t.Errorf("%s: unauthenticated bytes were returned", name)
		}
	}
	for name, open := range map[string]func() ([]byte, error){
		"another user":      func() ([]byte, error) { return openAudio(cipher, uuid.New(), id, 1, sealed) },
		"another recording": func() ([]byte, error) { return openAudio(cipher, user, uuid.New(), 1, sealed) },
		"another version":   func() ([]byte, error) { return openAudio(cipher, user, id, 2, sealed) },
		"another root key":  func() ([]byte, error) { return openAudio(recordingCipher(t, 1), user, id, 1, sealed) },
	} {
		if opened, err := open(); !errors.Is(err, ErrCrypto) || len(opened) != 0 {
			t.Errorf("%s: opened %d bytes, error = %v", name, len(opened), err)
		}
	}
}
