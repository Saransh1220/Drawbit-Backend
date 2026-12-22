package infrastructure

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestOpenRouterStreamEmitsBeforeCompletion(t *testing.T) {
	body, writer := io.Pipe()
	t.Cleanup(func() { _ = body.Close(); _ = writer.Close() })
	updates := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := readOpenRouterStream(body, func(delta string) error {
			updates <- delta
			return nil
		})
		done <- err
	}()
	if _, err := io.WriteString(writer, ": heartbeat\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-updates:
		if got != "hello" {
			t.Fatalf("delta = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("update was buffered until completion")
	}
	if _, err := io.WriteString(writer, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestOpenRouterStreamRejectsIncompleteOrFailedOutput(t *testing.T) {
	for _, suffix := range []string{"", "data: {\"error\":{\"message\":\"private\"}}\n\n", "data: [DONE]\n\n"} {
		body := strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n" + suffix)
		if _, err := readOpenRouterStream(body, func(string) error { return nil }); err == nil {
			t.Fatalf("accepted incomplete output with suffix %q", suffix)
		}
	}
}
