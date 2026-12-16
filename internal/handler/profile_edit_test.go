package handler

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"testing"
)

func TestProfileEdit(t *testing.T) {
	for name, want := range map[string]bool{"小明_01": true, "ab": false, "x@y.org": false, "a b": false, "a-b": true} {
		if profileName.MatchString(name) != want {
			t.Fatal(name)
		}
	}
	for _, size := range []int{64, 257} {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, size, size)), nil); err != nil {
			t.Fatal(err)
		}
		_, ok := profileAvatar("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b.Bytes()))
		if ok != (size == 64) {
			t.Fatal(size)
		}
	}
	if _, ok := profileAvatar("data:image/jpeg;base64,AAAA"); ok {
		t.Fatal("invalid image")
	}
	if v, ok := profileAvatar(""); !ok || v != "" {
		t.Fatal("reset")
	}
}
