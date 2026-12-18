package commands

import (
	"testing"

	"github.com/celestix/gotgproto/dispatcher"
	"github.com/celestix/gotgproto/types"
	"github.com/gotd/td/tg"
)

func TestSupportedMediaFilter(t *testing.T) {
	if supported, err := supportedMediaFilter(nil); supported || err != dispatcher.EndGroups {
		t.Fatalf("nil message: supported=%v err=%v", supported, err)
	}
	if supported, err := supportedMediaFilter(&types.Message{Message: &tg.Message{}}); supported || err != dispatcher.EndGroups {
		t.Fatalf("nil media: supported=%v err=%v", supported, err)
	}
	if supported, err := supportedMediaFilter(&types.Message{Message: &tg.Message{Media: &tg.MessageMediaDocument{}}}); !supported || err != nil {
		t.Fatalf("document: supported=%v err=%v", supported, err)
	}
	if supported, err := supportedMediaFilter(&types.Message{Message: &tg.Message{Media: &tg.MessageMediaPhoto{}}}); !supported || err != nil {
		t.Fatalf("photo: supported=%v err=%v", supported, err)
	}
	if supported, err := supportedMediaFilter(&types.Message{Message: &tg.Message{Media: &tg.MessageMediaEmpty{}}}); supported || err != nil {
		t.Fatalf("other media: supported=%v err=%v", supported, err)
	}
}

func TestIsLocalHost(t *testing.T) {
	cases := []struct {
		link string
		want bool
	}{
		{"http://localhost:8080/stream/1", true},
		{"http://127.0.0.1:8080/stream/1", true},
		{"https://example.com/stream/1", false},
		{"http://localhost.example.com/stream/1", false},
	}
	for _, tc := range cases {
		if got := isLocalHost(tc.link); got != tc.want {
			t.Fatalf("isLocalHost(%q) = %v, want %v", tc.link, got, tc.want)
		}
	}
}
