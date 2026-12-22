package nilda

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultMediaIdleTimeout is how long a media file's bytes may stop arriving before the read fails, when
// MediaOpen.IdleTimeout names no other time. It bounds a silence, never the whole download.
const DefaultMediaIdleTimeout = 60 * time.Second

// ErrMediaStalled is what reading a media file fails with when no byte came from Core for the idle timeout
// (MediaOpen.IdleTimeout). What was read before it is good: the rest can be asked for with MediaOpen.Range.
var ErrMediaStalled = errors.New("nilda: the media file stopped arriving")

// maxRangeHeader is the longest Range or If-Range OpenMediaFile passes on. One range of two 19-digit offsets is 45
// bytes; the header is a visitor's, so what is longer is not a range.
const maxRangeHeader = 256

// MediaOpen is how OpenMediaFile opens a file. The zero value is the whole file.
type MediaOpen struct {
	// Range is the visitor's own Range header, passed on as it came ("bytes=1048576-"), so a download that was cut
	// goes on where it stopped; "" for the whole file. Core serves one range: it answers a list of them, or a unit
	// other than bytes, with the whole file (MediaBytes.Status says which it was).
	Range string
	// IfRange is the visitor's If-Range header beside it: the ETag of the file they hold the first part of. When the
	// file has changed since, Core ignores Range and sends the new file whole, so two files are never joined into one.
	IfRange string
	// IdleTimeout is how long Core may send nothing while the file is being read: 0 is DefaultMediaIdleTimeout, below 0
	// is no limit. It counts only while a Read waits for Core — a visitor who takes the bytes slowly never meets it.
	IdleTimeout time.Duration
}

// OpenMediaFile is MediaFile with the visitor's Range passed on and an idle timeout the caller chooses — `media.read`.
//
// The read has no total timeout. Three things bound it: ctx (its deadline, or the visitor leaving when it is the
// request's own), 30 seconds for the answer to start, and MediaOpen.IdleTimeout for a Core that goes silent midway, which
// fails the read with ErrMediaStalled.
//
// Answer the visitor with what came: MediaBytes.Status (200 the whole file, 206 the part asked for), Size as
// Content-Length, ContentRange, ETag and AcceptRanges under their own names. Read the Status, not the request: a Range
// may be answered with the whole file. A range outside the file is an *APIError with Status 416 and its ContentRange
// ("bytes */<size>"), which is the header to answer the visitor's 416 with.
func (a *API) OpenMediaFile(ctx context.Context, id string, open MediaOpen) (*MediaBytes, error) {
	if a == nil {
		return nil, errNoAPI
	}
	if len(open.Range) > maxRangeHeader || len(open.IfRange) > maxRangeHeader {
		return nil, fmt.Errorf("nilda: a Range or If-Range longer than %d bytes is not one", maxRangeHeader)
	}
	m, err := a.Media(ctx, id)
	if err != nil {
		return nil, err
	}
	path := "/media/" + url.PathEscape(id) + "/file"
	// identity: Go's transport asks for gzip by itself and undoes it, and then says neither the length nor the range.
	header := http.Header{"Accept-Encoding": {"identity"}}
	if open.Range != "" {
		header.Set("Range", open.Range)
		if open.IfRange != "" {
			header.Set("If-Range", open.IfRange)
		}
	}
	client := a.stream // no total timeout: what bounds the read is below
	if client == nil {
		client = a.http
	}
	// The body is read under a context of its own, so a silence can end this one read and nothing else of the caller's.
	readCtx, cancel := context.WithCancelCause(ctx)
	res, err := a.doHeader(readCtx, client, http.MethodGet, path, nil, "", header)
	if err != nil {
		cancel(nil)
		return nil, err
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		defer cancel(nil)
		if err := a.readResponse(res, http.MethodGet, path, nil); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("nilda: Core answered %d for a media file, which is neither a file nor an error", res.StatusCode)
	}
	idle := open.IdleTimeout
	if idle == 0 {
		idle = DefaultMediaIdleTimeout
	}
	f := &MediaBytes{ReadCloser: &idleBody{body: res.Body, ctx: readCtx, cancel: cancel, idle: idle},
		Item: m, ContentType: res.Header.Get("Content-Type"), Size: res.ContentLength,
		Disposition: res.Header.Get("Content-Disposition"), Status: res.StatusCode, ETag: res.Header.Get("ETag"),
		AcceptRanges: res.Header.Get("Accept-Ranges"), Total: res.ContentLength}
	if res.StatusCode == http.StatusPartialContent {
		f.ContentRange = res.Header.Get("Content-Range")
		var ok bool
		// A part whose place is not said cannot be handed on: a caller that joined it to the rest would write a
		// broken file with a 206 that looked right.
		if f.Offset, f.Total, ok = parseContentRange(f.ContentRange, res.ContentLength); !ok {
			_ = f.Close()
			return nil, fmt.Errorf("nilda: Core answered part of a media file and its Content-Range %q does not say which part", f.ContentRange)
		}
	}
	return f, nil
}

// parseContentRange reads "bytes <first>-<last>/<total>": where the part starts and the whole file's length, -1 when
// the server did not know it ("*"). length is the answer's Content-Length, which must be the range's when it was sent.
func parseContentRange(v string, length int64) (first, total int64, ok bool) {
	spec, found := strings.CutPrefix(v, "bytes ")
	span, size, cut := strings.Cut(spec, "/")
	from, to, dash := strings.Cut(span, "-")
	if !found || !cut || !dash {
		return 0, 0, false
	}
	first, err1 := strconv.ParseInt(from, 10, 64)
	last, err2 := strconv.ParseInt(to, 10, 64)
	if err1 != nil || err2 != nil || first < 0 || last < first || (length >= 0 && length != last-first+1) {
		return 0, 0, false
	}
	if size == "*" {
		return first, -1, true
	}
	total, err := strconv.ParseInt(size, 10, 64)
	if err != nil || total <= last {
		return 0, 0, false
	}
	return first, total, true
}

// idleBody fails a read that waited idle for a byte. The clock runs only inside Read, so the time the caller takes to
// hand the bytes on — a visitor on a slow line — is never counted.
type idleBody struct {
	body   io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	if b.idle > 0 {
		t := time.AfterFunc(b.idle, func() { b.cancel(ErrMediaStalled) })
		defer t.Stop()
	}
	n, err := b.body.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && errors.Is(context.Cause(b.ctx), ErrMediaStalled) {
		return n, fmt.Errorf("%w: nothing came for %s", ErrMediaStalled, b.idle)
	}
	return n, err
}

func (b *idleBody) Close() error {
	err := b.body.Close()
	b.cancel(nil)
	return err
}
