package agent

import "testing"

func TestControlBufferCommitsOnlyOnceComplete(t *testing.T) {
	var buffer ControlBuffer
	if _, err := buffer.Write([]byte("partial ")); err != nil {
		t.Fatal(err)
	}
	if _, err := buffer.Write([]byte("message")); err != nil {
		t.Fatal(err)
	}
	message, err := buffer.Commit()
	if err != nil {
		t.Fatal(err)
	}
	if message != "partial message" {
		t.Fatalf("got %q", message)
	}
	if _, err := buffer.Commit(); err == nil {
		t.Fatal("second commit should be empty")
	}
}
