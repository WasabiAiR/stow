package local

import (
	"os"
	"testing"

	"github.com/graymeta/stow"
)

func TestItemStatError(t *testing.T) {
	c := &container{path: "testdata"}
	// A NUL byte makes Stat fail even when the parent directory exists.
	item, err := c.Item("bad\x00name")
	if _, ok := err.(*os.PathError); !ok || item != nil {
		t.Fatalf("invalid path: got (%v, %v), want a nil item and a path error", item, err)
	}

	item, err = c.Item("missing-item")
	if err != stow.ErrNotFound || item != nil {
		t.Fatalf("missing file: got (%v, %v), want a nil item and ErrNotFound", item, err)
	}
}
