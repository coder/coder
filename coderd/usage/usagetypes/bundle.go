package usagetypes

// Please read the package documentation before adding imports.
import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"slices"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// Usage bundles let airgapped deployments report usage offline. Coder rolls
// usage events up into a bundle file, an admin carries the file across the
// airgap and uploads it to Tallyman, and Tallyman verifies and ingests it.
//
// Every bundle starts with a magic line that names the format version:
//
//	Coder Workspaces Usage Bundle File Format V1.0
//
// Read it with ParseBundleHeader, then hand the rest of the stream to the
// reader for that version. A V1 bundle continues with "\n"-terminated lines:
//
//	{"version":1,"license_jti":"...","deployment_id":"...",...}   (V1BundleHeader)
//	{"id":"...","event_type":"...","event_data":{...},...}        (V1BundleEvent, event_count times)
//	{"checksum":"..."}                                            (V1BundleChecksum)
//
// The checksum is the lowercase hex HMAC-SHA512, keyed with the raw license
// JWT, of every byte above the checksum line, including the magic line and
// the line terminators. It protects against corruption and casual edits, not
// against a determined forger: the key is the license, which the customer
// holds.
//
// The V1 format must never change once released, because bundles generated
// by old Coder versions must remain readable by Tallyman. Add a new version
// instead.

// BundleFormatVersion is the version named by a bundle's magic line.
type BundleFormatVersion string

const (
	// BundleMagicPrefix starts the first line of every bundle. The format
	// version follows it.
	BundleMagicPrefix = "Coder Workspaces Usage Bundle File Format V"

	BundleFormatV1 BundleFormatVersion = "1.0"
	// BundleMagicV1 is the first line of every V1 bundle.
	BundleMagicV1 = BundleMagicPrefix + string(BundleFormatV1)
	// V1BundleHeaderVersion is the version field of V1 bundle headers.
	V1BundleHeaderVersion = 1

	// maxMagicLineBytes bounds the magic line, including the newline.
	maxMagicLineBytes = 128
	// maxV1LineBytes bounds every line after the magic line, including the
	// newline. Real lines are a few hundred bytes.
	maxV1LineBytes = 64 << 10
)

var (
	// ErrNotABundle is returned by ParseBundleHeader when the input does not
	// start with a bundle magic line.
	ErrNotABundle = xerrors.New("not a usage bundle: the first line must start with " + BundleMagicPrefix)
	// ErrBundleChecksumMismatch is returned by VerifyChecksum when the
	// checksum does not match, either because the bundle was modified or
	// corrupted, or because the key is not the license the bundle was
	// generated with.
	ErrBundleChecksumMismatch = xerrors.New("usage bundle checksum mismatch: the file was modified or a different license was used")
	// ErrBundleLicenseMismatch is returned by V1BundleHeader.Verify when the
	// bundle was generated with a different license.
	ErrBundleLicenseMismatch = xerrors.New("usage bundle was generated with a different license")
	// ErrBundleDeploymentNotLicensed is returned by V1BundleHeader.Verify when
	// the license does not cover the bundle's deployment.
	ErrBundleDeploymentNotLicensed = xerrors.New("usage bundle deployment is not covered by the license")
)

// UnsupportedBundleVersionError is returned by ParseBundleHeader for a
// well-formed magic line with an unknown version, for example a bundle from
// a newer Coder release.
type UnsupportedBundleVersionError struct {
	Version BundleFormatVersion
}

var _ error = UnsupportedBundleVersionError{}

func (e UnsupportedBundleVersionError) Error() string {
	return fmt.Sprintf("unsupported usage bundle format version %q", e.Version)
}

// ParseBundleHeader reads the magic line, and nothing more, from r and
// returns the bundle format version. Pass r on to the reader for that
// version, e.g. NewV1BundleReader.
//
// It returns ErrNotABundle if r does not start with a magic line, and
// UnsupportedBundleVersionError for versions this package cannot read. The
// returned version is always supported when err is nil.
//
// It reads one byte at a time so it never consumes past the magic line; wrap
// slow readers in a bufio.Reader first.
func ParseBundleHeader(r io.Reader) (BundleFormatVersion, error) {
	line := make([]byte, 0, maxMagicLineBytes)
	b := make([]byte, 1)
	for {
		if _, err := io.ReadFull(r, b); err != nil {
			if xerrors.Is(err, io.EOF) {
				return "", ErrNotABundle
			}
			return "", xerrors.Errorf("read bundle magic line: %w", err)
		}
		if b[0] == '\n' {
			break
		}
		line = append(line, b[0])
		if len(line) >= maxMagicLineBytes {
			return "", ErrNotABundle
		}
	}

	if !bytes.HasPrefix(line, []byte(BundleMagicPrefix)) {
		return "", ErrNotABundle
	}
	if bytes.IndexByte(line, '\r') >= 0 {
		return "", xerrors.New("usage bundle must use \\n line endings")
	}
	version := BundleFormatVersion(line[len(BundleMagicPrefix):])
	if version != BundleFormatV1 {
		return "", UnsupportedBundleVersionError{Version: version}
	}
	return version, nil
}

// V1BundleHeader is the line after the magic line in a V1 bundle, and
// describes its contents.
type V1BundleHeader struct {
	// Version must be V1BundleHeaderVersion.
	Version int `json:"version"`
	// LicenseJTI is the `jti` claim of the license whose JWT keys the
	// checksum.
	LicenseJTI   string    `json:"license_jti"`
	DeploymentID uuid.UUID `json:"deployment_id"`
	// BundleID uniquely identifies the bundle. Tallyman accepts each bundle
	// ID once per deployment.
	BundleID uuid.UUID `json:"bundle_id"`
	// EventCount is the number of event lines in the bundle.
	EventCount int64 `json:"event_count"`
	// PeriodStart (inclusive) and PeriodEnd (exclusive) bound the created_at
	// of every event in the bundle. They are equal for an empty bundle.
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
	CreatedAt   time.Time `json:"created_at"`
}

// Valid validates the header fields.
func (h V1BundleHeader) Valid() error {
	if h.Version != V1BundleHeaderVersion {
		return xerrors.Errorf("unsupported version %d, expected %d", h.Version, V1BundleHeaderVersion)
	}
	if h.LicenseJTI == "" {
		return xerrors.New("license_jti is required")
	}
	if h.DeploymentID == uuid.Nil {
		return xerrors.New("deployment_id is required")
	}
	if h.BundleID == uuid.Nil {
		return xerrors.New("bundle_id is required")
	}
	if h.EventCount < 0 {
		return xerrors.New("event_count cannot be negative")
	}
	if h.PeriodStart.IsZero() {
		return xerrors.New("period_start is required")
	}
	if h.PeriodEnd.IsZero() {
		return xerrors.New("period_end is required")
	}
	if h.PeriodEnd.Before(h.PeriodStart) {
		return xerrors.New("period_end cannot be before period_start")
	}
	if h.CreatedAt.IsZero() {
		return xerrors.New("created_at is required")
	}
	return nil
}

// V1BundleHeaderVerifyParams are the values a V1 bundle header must match.
type V1BundleHeaderVerifyParams struct {
	// LicenseJTI is the `jti` claim of the license whose JWT is used as the
	// checksum key. Required.
	LicenseJTI string
	// DeploymentIDs is the license's `deployment_ids` claim. If it is not
	// empty, the bundle's deployment must be in it.
	DeploymentIDs []string
}

// Verify validates the header and checks it against the license it is being
// read with. It returns ErrBundleLicenseMismatch or
// ErrBundleDeploymentNotLicensed (wrapped) if the header does not match.
//
// V1BundleReader.Header only validates the header's own fields, so call
// Verify before trusting the header.
func (h V1BundleHeader) Verify(p V1BundleHeaderVerifyParams) error {
	if p.LicenseJTI == "" {
		return xerrors.New("license jti is required to verify a usage bundle")
	}
	if err := h.Valid(); err != nil {
		return xerrors.Errorf("invalid header: %w", err)
	}
	if h.LicenseJTI != p.LicenseJTI {
		return xerrors.Errorf("bundle license_jti %q does not match license %q: %w", h.LicenseJTI, p.LicenseJTI, ErrBundleLicenseMismatch)
	}
	if len(p.DeploymentIDs) > 0 && !slices.ContainsFunc(p.DeploymentIDs, func(id string) bool {
		parsed, err := uuid.Parse(id)
		return err == nil && parsed == h.DeploymentID
	}) {
		return xerrors.Errorf("deployment %s: %w", h.DeploymentID, ErrBundleDeploymentNotLicensed)
	}
	return nil
}

// V1BundleEvent is a single (rolled up) usage event in a V1 bundle. It has
// the same shape as TallymanV1IngestEvent.
type V1BundleEvent struct {
	// ID is unique within the bundle. It does not need to be unique across
	// bundles.
	ID        string          `json:"id"`
	EventType UsageEventType  `json:"event_type"`
	EventData json.RawMessage `json:"event_data"`
	CreatedAt time.Time       `json:"created_at"`
}

// Valid validates the event, including the event data. It does not check the
// event against the bundle header.
func (e V1BundleEvent) Valid() error {
	if e.ID == "" {
		return xerrors.New("id is required")
	}
	if e.CreatedAt.IsZero() {
		return xerrors.New("created_at is required")
	}
	// ParseEvent accepts `null` as a no-op, which would let a zero-valued
	// event through.
	if trimmed := bytes.TrimSpace(e.EventData); len(trimmed) == 0 || trimmed[0] != '{' {
		return xerrors.New("event_data must be a JSON object")
	}
	if _, err := ParseEventWithType(e.EventType, e.EventData); err != nil {
		return xerrors.Errorf("event_data: %w", err)
	}
	return nil
}

// V1BundleChecksum is the final line of a V1 bundle.
type V1BundleChecksum struct {
	// Checksum is the lowercase hex HMAC-SHA512 of all preceding bytes, keyed
	// with the license JWT.
	Checksum string `json:"checksum"`
}

// v1EventValidator validates events against the header and each other. It is
// shared by the writer and the reader, so the writer can never produce a
// bundle the reader rejects.
type v1EventValidator struct {
	header V1BundleHeader
	seen   map[string]struct{}
}

func newV1EventValidator(header V1BundleHeader) *v1EventValidator {
	return &v1EventValidator{header: header, seen: map[string]struct{}{}}
}

func (v *v1EventValidator) validate(e V1BundleEvent) error {
	if err := e.Valid(); err != nil {
		return err
	}
	if e.CreatedAt.Before(v.header.PeriodStart) || !e.CreatedAt.Before(v.header.PeriodEnd) {
		return xerrors.Errorf("created_at %s is outside of the bundle period [%s, %s)",
			e.CreatedAt.Format(time.RFC3339), v.header.PeriodStart.Format(time.RFC3339), v.header.PeriodEnd.Format(time.RFC3339))
	}
	if _, ok := v.seen[e.ID]; ok {
		return xerrors.Errorf("duplicate event id %q", e.ID)
	}
	v.seen[e.ID] = struct{}{}
	return nil
}

// V1BundleReader streams a V1 bundle after its magic line, accumulating the
// checksum as it goes. Call Header, then Next until it returns io.EOF, then
// VerifyChecksum.
//
// Events are returned before the checksum has been verified. Do not act on
// them until VerifyChecksum succeeds.
//
// Any error other than io.EOF from Next is sticky.
type V1BundleReader struct {
	r   *bufio.Reader
	mac hash.Hash

	header     V1BundleHeader
	headerRead bool
	validator  *v1EventValidator
	eventsRead int64
	verified   bool
	err        error
}

// NewV1BundleReader returns a reader for a V1 bundle whose magic line has
// already been consumed by ParseBundleHeader. The key must be the raw license
// JWT the bundle was generated with.
//
// Every line is limited to 64 KiB. Callers should limit the total size of r
// themselves, e.g. with http.MaxBytesReader.
func NewV1BundleReader(r io.Reader, key []byte) (*V1BundleReader, error) {
	if len(key) == 0 {
		return nil, xerrors.New("key is required")
	}
	mac := hmac.New(sha512.New, key)
	// ParseBundleHeader consumed the magic line, which is covered by the
	// checksum.
	_, _ = mac.Write([]byte(BundleMagicV1 + "\n"))
	return &V1BundleReader{
		r:   bufio.NewReaderSize(r, maxV1LineBytes),
		mac: mac,
	}, nil
}

// Header reads (on the first call) and returns the validated header.
func (r *V1BundleReader) Header() (V1BundleHeader, error) {
	if r.err != nil {
		return V1BundleHeader{}, r.err
	}
	if r.headerRead {
		return r.header, nil
	}

	line, err := r.readLine("header")
	if err != nil {
		return V1BundleHeader{}, r.fail(err)
	}
	_, _ = r.mac.Write(line)
	var header V1BundleHeader
	if err := unmarshalStrict(line[:len(line)-1], &header); err != nil {
		return V1BundleHeader{}, r.fail(xerrors.Errorf("decode header: %w", err))
	}
	if err := header.Valid(); err != nil {
		return V1BundleHeader{}, r.fail(xerrors.Errorf("invalid header: %w", err))
	}

	r.header = header
	r.headerRead = true
	r.validator = newV1EventValidator(header)
	return header, nil
}

// Next reads, validates and returns the next event. It reads the header
// first if Header has not been called. It returns io.EOF once the header's
// event_count events have been read.
func (r *V1BundleReader) Next() (V1BundleEvent, error) {
	if _, err := r.Header(); err != nil {
		return V1BundleEvent{}, err
	}
	if r.eventsRead >= r.header.EventCount {
		return V1BundleEvent{}, io.EOF
	}

	i := r.eventsRead
	line, err := r.readLine(fmt.Sprintf("event %d", i))
	if err != nil {
		return V1BundleEvent{}, r.fail(err)
	}
	_, _ = r.mac.Write(line)
	var event V1BundleEvent
	if err := unmarshalStrict(line[:len(line)-1], &event); err != nil {
		return V1BundleEvent{}, r.fail(xerrors.Errorf("decode event %d: %w", i, err))
	}
	if err := r.validator.validate(event); err != nil {
		return V1BundleEvent{}, r.fail(xerrors.Errorf("invalid event %d (%q): %w", i, event.ID, err))
	}
	r.eventsRead++
	return event, nil
}

// VerifyChecksum reads and validates any events that have not been read yet,
// then reads the checksum line, checks that nothing follows it, and compares
// it with the checksum accumulated over everything above it.
//
// It returns ErrBundleChecksumMismatch if the checksum does not match.
func (r *V1BundleReader) VerifyChecksum() error {
	for {
		_, err := r.Next()
		if xerrors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if r.verified {
		return nil
	}

	line, err := r.readLine("checksum line")
	if err != nil {
		return r.fail(err)
	}
	var checksum V1BundleChecksum
	if err := unmarshalStrict(line[:len(line)-1], &checksum); err != nil {
		return r.fail(xerrors.Errorf("decode checksum line: %w", err))
	}
	if _, err := r.r.ReadByte(); !xerrors.Is(err, io.EOF) {
		if err != nil {
			return r.fail(xerrors.Errorf("read bundle: %w", err))
		}
		return r.fail(xerrors.New("unexpected data after the checksum line"))
	}
	expected := hex.EncodeToString(r.mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(checksum.Checksum)) {
		return r.fail(ErrBundleChecksumMismatch)
	}

	r.verified = true
	return nil
}

func (r *V1BundleReader) fail(err error) error {
	r.err = err
	return err
}

// readLine returns the next line, including its "\n" terminator.
func (r *V1BundleReader) readLine(what string) ([]byte, error) {
	line, err := r.r.ReadSlice('\n')
	switch {
	case xerrors.Is(err, bufio.ErrBufferFull):
		return nil, xerrors.Errorf("%s exceeds %d bytes", what, maxV1LineBytes)
	case xerrors.Is(err, io.EOF) && len(line) == 0:
		return nil, xerrors.Errorf("unexpected end of usage bundle, expected %s", what)
	case xerrors.Is(err, io.EOF):
		return nil, xerrors.New("usage bundle must end with a newline")
	case err != nil:
		return nil, xerrors.Errorf("read bundle: %w", err)
	}
	if bytes.IndexByte(line, '\r') >= 0 {
		return nil, xerrors.New("usage bundle must use \\n line endings")
	}
	// ReadSlice's buffer is reused by the next read.
	return bytes.Clone(line), nil
}

// V1Bundle is a fully read and verified V1 bundle.
type V1Bundle struct {
	Header V1BundleHeader
	Events []V1BundleEvent
}

// ReadV1Bundle reads an entire bundle into memory, verifies its checksum and
// returns it. It fails for bundles that are not V1. It is a convenience
// wrapper around ParseBundleHeader and V1BundleReader; callers should limit
// the size of r themselves.
func ReadV1Bundle(r io.Reader, key []byte) (*V1Bundle, error) {
	br := bufio.NewReader(r)
	if _, err := ParseBundleHeader(br); err != nil {
		return nil, err
	}
	reader, err := NewV1BundleReader(br, key)
	if err != nil {
		return nil, err
	}
	header, err := reader.Header()
	if err != nil {
		return nil, err
	}
	// Don't trust event_count for preallocation.
	var events []V1BundleEvent
	for {
		event, err := reader.Next()
		if xerrors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	if err := reader.VerifyChecksum(); err != nil {
		return nil, err
	}
	return &V1Bundle{Header: header, Events: events}, nil
}

// V1BundleWriter writes a V1 bundle while computing its checksum. Write the
// events with WriteEvent, then call Close to write the checksum line. The
// output is incomplete and invalid until Close succeeds.
type V1BundleWriter struct {
	out       io.Writer
	mac       hash.Hash
	signed    io.Writer // writes to out and mac
	header    V1BundleHeader
	validator *v1EventValidator
	written   int64
	closed    bool
	err       error // sticky
}

// NewV1BundleWriter validates the header and writes the magic and header
// lines to w. The key must be the raw license JWT identified by
// header.LicenseJTI.
func NewV1BundleWriter(w io.Writer, key []byte, header V1BundleHeader) (*V1BundleWriter, error) {
	if len(key) == 0 {
		return nil, xerrors.New("key is required")
	}
	if err := header.Valid(); err != nil {
		return nil, xerrors.Errorf("invalid header: %w", err)
	}

	mac := hmac.New(sha512.New, key)
	bw := &V1BundleWriter{
		out:       w,
		mac:       mac,
		signed:    io.MultiWriter(w, mac),
		header:    header,
		validator: newV1EventValidator(header),
	}
	if err := bw.writeLine([]byte(BundleMagicV1)); err != nil {
		return nil, err
	}
	if err := bw.writeJSONLine(header); err != nil {
		return nil, err
	}
	return bw, nil
}

// WriteEvent validates and writes a single event.
func (w *V1BundleWriter) WriteEvent(e V1BundleEvent) error {
	if w.err != nil {
		return w.err
	}
	if w.closed {
		return xerrors.New("bundle writer is closed")
	}
	if w.written >= w.header.EventCount {
		return xerrors.Errorf("header event_count is %d, cannot write more events", w.header.EventCount)
	}
	if err := w.validator.validate(e); err != nil {
		return xerrors.Errorf("invalid event %q: %w", e.ID, err)
	}
	if err := w.writeJSONLine(e); err != nil {
		return err
	}
	w.written++
	return nil
}

// Close checks that the header's event count was written and writes the
// checksum line. It does not close the underlying writer.
func (w *V1BundleWriter) Close() error {
	if w.err != nil {
		return w.err
	}
	if w.closed {
		return nil
	}
	if w.written != w.header.EventCount {
		return xerrors.Errorf("header event_count is %d but %d events were written", w.header.EventCount, w.written)
	}
	line, err := json.Marshal(V1BundleChecksum{Checksum: hex.EncodeToString(w.mac.Sum(nil))})
	if err != nil {
		return xerrors.Errorf("marshal checksum: %w", err)
	}
	// The checksum line is not part of the signed content.
	if _, err := w.out.Write(append(line, '\n')); err != nil {
		w.err = xerrors.Errorf("write checksum: %w", err)
		return w.err
	}
	w.closed = true
	return nil
}

func (w *V1BundleWriter) writeJSONLine(v any) error {
	// json.Marshal never emits raw newlines, and compacts json.RawMessage.
	line, err := json.Marshal(v)
	if err != nil {
		w.err = xerrors.Errorf("marshal %T: %w", v, err)
		return w.err
	}
	if len(line)+1 > maxV1LineBytes {
		w.err = xerrors.Errorf("%T line exceeds %d bytes", v, maxV1LineBytes)
		return w.err
	}
	return w.writeLine(line)
}

func (w *V1BundleWriter) writeLine(line []byte) error {
	if bytes.ContainsAny(line, "\r\n") {
		w.err = xerrors.New("bundle line cannot contain line breaks")
		return w.err
	}
	if _, err := w.signed.Write(append(line, '\n')); err != nil {
		w.err = xerrors.Errorf("write bundle: %w", err)
		return w.err
	}
	return nil
}

// unmarshalStrict decodes a single JSON value, rejecting unknown fields and
// trailing data.
func unmarshalStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		// Never return (a wrapped) io.EOF: callers of Next would mistake it
		// for the end of the events.
		if xerrors.Is(err, io.EOF) {
			return xerrors.New("empty line")
		}
		return err
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		return xerrors.New("unexpected data after JSON value")
	}
	return nil
}
