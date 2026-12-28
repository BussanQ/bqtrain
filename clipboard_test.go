package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"testing"
)

func TestCanvasPNGValidation(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(b.Bytes())
	raw, err := validateCanvasPNG(data)
	if err != nil || !bytes.Equal(raw, b.Bytes()) {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "zz!", data[:len(data)-16], base64.StdEncoding.EncodeToString([]byte("<html/>"))} {
		if _, err := validateCanvasPNG(bad); err == nil {
			t.Fatal("invalid clipboard image accepted")
		}
	}
}
