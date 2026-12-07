package telegram

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestBotPhotoJPEGLimitsAndPassthrough(t *testing.T) {
	var encoded bytes.Buffer
	pixel := image.NewGray(image.Rect(0, 0, 1, 1))
	if err := jpeg.Encode(&encoded, pixel, nil); err != nil {
		t.Fatal(err)
	}
	if photo, err := botPhotoJPEG(encoded.Bytes()); err != nil || !bytes.Equal(photo, encoded.Bytes()) {
		t.Fatal("existing JPEG was not preserved")
	}
	encoded.Reset()
	if err := png.Encode(&encoded, pixel); err != nil {
		t.Fatal(err)
	}
	oversized := encoded.Bytes()
	binary.BigEndian.PutUint32(oversized[16:], 4097)
	binary.BigEndian.PutUint32(oversized[29:], crc32.ChecksumIEEE(oversized[12:29]))
	if _, err := botPhotoJPEG(oversized); !errors.Is(err, ErrPhotoRejected) {
		t.Fatal("accepted oversized PNG")
	}
	if _, err := botPhotoJPEG([]byte("not an image")); !errors.Is(err, ErrPhotoRejected) {
		t.Fatal("accepted invalid upload")
	}
}
