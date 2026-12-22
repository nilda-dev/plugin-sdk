package nilda

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestAMediaFileIsNotCutByTheAPIClientsTimeout is the 2026-11-11 review's finding 8: the 30-second client's timeout
// covers the body, so a paid download read slowly stopped at 30 seconds. Here the API client's timeout is shortened to
// make the same thing visible in milliseconds.
func TestAMediaFileIsNotCutByTheAPIClientsTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/media/m1" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"id":"m1","filename":"big.zip","size_bytes":6}}`)
			return
		}
		w.Header().Set("Content-Length", "6")
		for i := 0; i < 6; i++ {
			_, _ = w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
	}))
	defer srv.Close()
	api := newAPI(srv.URL, "tok", nil)
	api.http.Timeout = 100 * time.Millisecond
	f, err := api.MediaFile(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil || len(b) != 6 {
		t.Fatalf("read %d bytes, %v: the download was cut", len(b), err)
	}
	if api.stream.Timeout != 0 {
		t.Fatalf("the stream client has a total timeout of %s", api.stream.Timeout)
	}
}

// mediaCore answers a media item and hands its file route to serve.
func mediaCore(t *testing.T, serve http.HandlerFunc) *API {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/media/m1" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"id":"m1","filename":"big.zip","size_bytes":10}}`)
			return
		}
		if r.URL.Path != "/media/m1/file" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("Core was asked for %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		serve(w, r)
	}))
	t.Cleanup(srv.Close)
	return newAPI(srv.URL, "tok", nil)
}

// TestAMediaFilesRangeIsPassedOn: a visitor's Range and If-Range reach Core as they came, and what came back says which
// part it is — the part, the whole file when it changed, and 416 with the length for a range outside it.
func TestAMediaFilesRangeIsPassedOn(t *testing.T) {
	api := mediaCore(t, func(w http.ResponseWriter, r *http.Request) {
		if enc := r.Header.Get("Accept-Encoding"); enc != "identity" {
			t.Errorf("the file was asked for with Accept-Encoding %q: a compressed answer says neither length nor range", enc)
		}
		w.Header().Set("ETag", `"v2"`)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", "attachment; filename=big.zip")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
	})
	for _, c := range []struct {
		name          string
		open          MediaOpen
		status        int
		body          string
		contentRange  string
		offset, total int64
	}{
		{"whole", MediaOpen{}, 200, "0123456789", "", 0, 10},
		{"the rest", MediaOpen{Range: "bytes=4-"}, 206, "456789", "bytes 4-9/10", 4, 10},
		{"the rest of the same file", MediaOpen{Range: "bytes=4-5", IfRange: `"v2"`}, 206, "45", "bytes 4-5/10", 4, 10},
		{"a file changed since", MediaOpen{Range: "bytes=4-", IfRange: `"v1"`}, 200, "0123456789", "", 0, 10},
		{"If-Range with no Range", MediaOpen{IfRange: `"v1"`}, 200, "0123456789", "", 0, 10},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, err := api.OpenMediaFile(context.Background(), "m1", c.open)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			b, err := io.ReadAll(f)
			if err != nil || string(b) != c.body {
				t.Fatalf("read %q, %v; want %q", b, err, c.body)
			}
			if f.Status != c.status || f.ContentRange != c.contentRange || f.Offset != c.offset || f.Total != c.total ||
				f.Size != int64(len(c.body)) || f.ETag != `"v2"` || f.AcceptRanges != "bytes" || f.Item.Filename != "big.zip" {
				t.Errorf("answered %+v", f)
			}
		})
	}

	_, err := api.OpenMediaFile(context.Background(), "m1", MediaOpen{Range: "bytes=10-"})
	var refused *APIError
	if !errors.As(err, &refused) || refused.Status != 416 || refused.ContentRange != "bytes */10" {
		t.Errorf("a range past the end answered %v, want a 416 that says the length", err)
	}
	if _, err := api.OpenMediaFile(context.Background(), "m1", MediaOpen{Range: "bytes=" + strings.Repeat("1", 300)}); err == nil ||
		errors.As(err, new(*APIError)) {
		t.Errorf("a 300-byte range reached Core: %v", err)
	}
	if _, err := (*API)(nil).OpenMediaFile(context.Background(), "m1", MediaOpen{}); err == nil {
		t.Error("a plugin with no API read a file")
	}
}

// TestAMediaPartThatDoesNotSayWhichIsRefused: a 206 whose Content-Range is missing, unreadable or not the length that
// came is no part a caller may join to the rest.
func TestAMediaPartThatDoesNotSayWhichIsRefused(t *testing.T) {
	for _, contentRange := range []string{"", "bytes 4-9", "bytes 4-8/10", "bytes 9-4/10", "bytes 4-9/9", "items 4-9/10"} {
		api := mediaCore(t, func(w http.ResponseWriter, _ *http.Request) {
			if contentRange != "" {
				w.Header().Set("Content-Range", contentRange)
			}
			w.Header().Set("Content-Length", "6")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "456789")
		})
		if f, err := api.OpenMediaFile(context.Background(), "m1", MediaOpen{Range: "bytes=4-"}); err == nil {
			t.Errorf("Content-Range %q was taken as %+v", contentRange, f)
			_ = f.Close()
		}
	}
	api := mediaCore(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 4-9/*")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "456789")
	})
	f, err := api.OpenMediaFile(context.Background(), "m1", MediaOpen{Range: "bytes=4-"})
	if err != nil || f.Offset != 4 || f.Total != -1 {
		t.Fatalf("a part of a file of unknown length answered %+v, %v", f, err)
	}
	_ = f.Close()
}

// TestAMediaFileThatStallsFails: Core sends the first bytes and then nothing. The read ends with ErrMediaStalled and
// what came before it — not after a total time, and not never.
func TestAMediaFileThatStallsFails(t *testing.T) {
	gone := make(chan struct{})
	api := mediaCore(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "01234")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // the plugin hung up: Core's side is let go too
		close(gone)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f, err := api.OpenMediaFile(ctx, "m1", MediaOpen{IdleTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if string(b) != "01234" || !errors.Is(err, ErrMediaStalled) || ctx.Err() != nil {
		t.Fatalf("read %q and %v, want what came and ErrMediaStalled", b, err)
	}
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Error("the request to Core was left open after the stall")
	}
}

// TestASlowVisitorIsNotAStall: the idle clock runs only while a read waits for Core. A visitor who takes longer than it
// between two reads gets the whole file.
func TestASlowVisitorIsNotAStall(t *testing.T) {
	want := bytes.Repeat([]byte("x"), 64<<10)
	api := mediaCore(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(want) })
	f, err := api.OpenMediaFile(context.Background(), "m1", MediaOpen{IdleTimeout: 80 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var got []byte
	buf := make([]byte, 16<<10)
	for {
		n, err := io.ReadFull(f, buf)
		got = append(got, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("cut after %d bytes: %v", len(got), err)
		}
		time.Sleep(120 * time.Millisecond) // the visitor's own time
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("read %d of %d bytes", len(got), len(want))
	}
}

// TestTheCallersContextStillEndsAMediaRead: with the idle limit off, ctx is the bound, and its own error is what is said.
func TestTheCallersContextStillEndsAMediaRead(t *testing.T) {
	api := mediaCore(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "0")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	f, err := api.OpenMediaFile(ctx, "m1", MediaOpen{IdleTimeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := io.ReadAll(f); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrMediaStalled) {
		t.Fatalf("the read ended with %v, want the caller's own deadline", err)
	}
}

// TestCoresFileRouteServesARange holds what OpenMediaFile and the test kit's fake say of Core to its source.
func TestCoresFileRouteServesARange(t *testing.T) {
	src := from(t, coreSource(t, "internal", "media", "handlers.go"), "func writeFile(", "media/handlers.go")
	for _, want := range []string{`c.GetHeader("Range")`, `c.GetHeader("If-Range")`, `c.Header("ETag", etag)`,
		`c.Header("Accept-Ranges", "bytes")`, `"bytes */"+`, "http.StatusPartialContent", `strings.Contains(spec, ",")`} {
		if !strings.Contains(src, want) {
			t.Errorf("Core's writeFile no longer has %s — OpenMediaFile's doc says it does", want)
		}
	}
}
