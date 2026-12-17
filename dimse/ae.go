package dimse

import (
	"crypto/tls"
	"fmt"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

// Default timeouts mirror the pynetdicom defaults (dimse.md "Application Entity"). All are
// also overridable per association via context deadlines.
const (
	defaultACSETimeout    = 30 * time.Second // association negotiation/release
	defaultDIMSETimeout   = 30 * time.Second // awaiting a DIMSE response
	defaultNetworkTimeout = 60 * time.Second // idle association
	defaultMaxPDULength   = MaxPDULength(16382)
)

// aeConfig holds the per-AE knobs set by functional options. There is no global mutable
// state (PRD §9.4); every AE carries its own configuration.
type aeConfig struct {
	acseTimeout       time.Duration
	dimseTimeout      time.Duration
	networkTimeout    time.Duration
	connectionTimeout time.Duration // 0 = no explicit TCP-connect timeout
	maxPDULength      MaxPDULength

	implementationClassUID dicom.UID
	implementationVersion  string

	// tlsConfig, when non-nil, secures every transport this AE opens: an outbound SCU connection
	// dials over TLS and an inbound SCP listener terminates TLS. It is nil by default, so an AE
	// with no WithTLS runs over plaintext TCP, unchanged. The config is never mutated in place;
	// each transport clones it before adjusting per-connection fields.
	tlsConfig *tls.Config

	// maxElementLen, maxMessageBytes and maxInflatedBytes hold the receive limits a caller set; the
	// matching *Set flag is false when the option was not given, so NewAE validates only what the
	// caller asked for.
	maxElementLen           uint32
	maxElementLenSet        bool
	maxDecompressedBytes    int64
	maxDecompressedBytesSet bool
	maxMessageBytes         int64
	maxMessageBytesSet      bool
	maxInflatedBytes        int64
	maxInflatedBytesSet     bool
	// limits is the resolved form NewAE builds once from the fields above. Every association the AE
	// opens or accepts copies it, so no receive path re-derives it per PDU or per message.
	limits receiveLimits
}

// AEOption configures an AE at construction.
type AEOption func(*aeConfig)

// WithACSETimeout sets the association negotiation/release timeout (default 30s).
func WithACSETimeout(d time.Duration) AEOption {
	return func(c *aeConfig) { c.acseTimeout = d }
}

// WithDIMSETimeout sets the timeout awaiting a DIMSE response (default 30s).
func WithDIMSETimeout(d time.Duration) AEOption {
	return func(c *aeConfig) { c.dimseTimeout = d }
}

// WithNetworkTimeout sets the idle-association timeout (default 60s).
func WithNetworkTimeout(d time.Duration) AEOption {
	return func(c *aeConfig) { c.networkTimeout = d }
}

// WithConnectionTimeout sets the TCP-connect timeout (default none).
func WithConnectionTimeout(d time.Duration) AEOption {
	return func(c *aeConfig) { c.connectionTimeout = d }
}

// WithMaxPDULength sets the maximum PDU length to advertise (default 16382; 0 = unlimited,
// resolved at fragmentation time against the local send cap — Codex DIMSE-005).
func WithMaxPDULength(n MaxPDULength) AEOption {
	return func(c *aeConfig) { c.maxPDULength = n }
}

// WithImplementationClassUID sets the Implementation Class UID advertised in the
// A-ASSOCIATE user information (PS3.7 D.3.3.2).
func WithImplementationClassUID(uid dicom.UID) AEOption {
	return func(c *aeConfig) { c.implementationClassUID = uid }
}

// WithImplementationVersionName sets the Implementation Version Name advertised in the
// A-ASSOCIATE user information (PS3.7 D.3.3.2).
func WithImplementationVersionName(name string) AEOption {
	return func(c *aeConfig) { c.implementationVersion = name }
}

// WithTLS secures the AE's transport with cfg, applied to BOTH outbound SCU connections (which
// dial over TLS) and the inbound SCP listener (which terminates TLS). Peer-certificate
// verification is on by default: the library never sets InsecureSkipVerify, so a caller who needs
// it must set it explicitly on cfg (the deliberate, auditable escape hatch). The library enforces a
// TLS 1.2 floor: any cfg.MinVersion below 1.2 (unset, or a pinned 1.0/1.1) is raised to 1.2,
// preferring 1.3 where the peer supports it (automatic once the floor is 1.2); a caller-pinned
// higher floor is preserved. Mutual TLS is configured through
// cfg: the SCU supplies client certificates in cfg.Certificates, and the SCP requires them with
// cfg.ClientAuth = tls.RequireAndVerifyClientCert plus cfg.ClientCAs. A nil cfg leaves the AE on
// plaintext TCP (the default). Certificates and keys come from environment or files, never
// hard-coded, and are never logged (PRD §9.7, §9.8).
func WithTLS(cfg *tls.Config) AEOption {
	return func(c *aeConfig) {
		// Clone on apply so a caller that mutates or reuses cfg after NewAE cannot change this AE's
		// trust roots, certificates, or verification settings: the per-AE config is immutable and
		// concurrent Associate calls must not race a caller-side mutation.
		if cfg == nil {
			c.tlsConfig = nil
			return
		}
		c.tlsConfig = cfg.Clone()
	}
}

// WithMaxElementLen sets the largest single data element value, in bytes, that this AE decodes from
// an inbound DIMSE data set (default 256 MiB, the dicom package default). It applies to every data
// set the AE receives: a C-STORE on its Server, and the C-FIND, C-GET and C-MOVE responses and
// C-STORE sub-operations its associations receive. A longer element fails the message before its
// value is allocated. A Server answers such a C-STORE with 0xA700 "Refused: Out of Resources"
// (PS3.4 Table B.2-1) and the association continues, because the whole message has been read; on
// any other message the association ends. For encapsulated pixel data the limit applies to the
// whole fragment stream, not to each fragment. For a Deflated data set it applies to the inflated
// element.
//
// The check runs when the data set is decoded, after the whole message has been received, so this
// limit does not bound the bytes a message holds while it arrives: WithMaxMessageBytes does. Set
// both on a small receiver. Raising this limit lets the decoder copy a larger value out of
// the reassembled message, so one in-flight message uses at least twice its size (the reassembled
// bytes plus the decoded values), plus buffer-growth slack. Each concurrent association can hold
// one such message. n must be greater than zero and no greater than the message limit (see
// WithMaxMessageBytes); NewAE returns a *ValidationError otherwise.
func WithMaxElementLen(n uint32) AEOption {
	return func(c *aeConfig) {
		c.maxElementLen = n
		c.maxElementLenSet = true
	}
}

// WithMaxMessageBytes sets the largest reassembled DIMSE message, in bytes as received on the wire
// (command set plus data set), that this AE accepts (default 2 GiB). It applies to every message the
// AE receives, on its Server and on its outbound associations. A peer that sends more is refused
// before the extra bytes are stored. The rest of that message is never read, so the association
// cannot stay in step and ends: a Server sends an A-ABORT.
//
// For a Deflated Explicit VR Little Endian data set the bytes on the wire are compressed, so this
// limit alone would not bound the decoded data set. When n is below the dicom package's 4 GiB
// inflated-size default and WithMaxInflatedBytes is not given, the inflated size of a deflated data
// set is limited to n as well, so a data set this limit would refuse uncompressed is not accepted
// because the peer deflated it. WithMaxInflatedBytes overrides that.
//
// Lower it to bound the bytes a small receiver holds. A message up to n bytes is held in memory and
// then decoded, and a decoded value is allocated only as its bytes arrive, never from a declared
// length alone. One in-flight message therefore uses at least its size on the wire plus its decoded
// size. The decoded size is not bounded by n: a decoded data set can be several times larger than
// its encoded form, and a value read from an inflated stream grows its buffer as the bytes arrive.
// Size a receiver by measurement with its own data. Each concurrent association can hold one such
// message. n must be greater than zero, and no smaller than an element limit set with
// WithMaxElementLen; NewAE returns a *ValidationError otherwise.
func WithMaxMessageBytes(n int64) AEOption {
	return func(c *aeConfig) {
		c.maxMessageBytes = n
		c.maxMessageBytesSet = true
	}
}

// WithMaxInflatedBytes sets the largest size, in bytes after inflation, of a Deflated Explicit VR
// Little Endian data set this AE decodes (default: the dicom package's 4 GiB, or the message limit
// when WithMaxMessageBytes sets one below that). It has no effect on the other transfer syntaxes,
// which are not compressed in transit. A data set that inflates past n is refused with a
// *dicom.LimitExceededError before the excess is decoded. A Server answers such a C-STORE with 0xA700
// "Refused: Out of Resources" (PS3.4 Table B.2-1) and the association continues, because the whole
// message has been read; on any other message the association ends. n must be greater than zero;
// NewAE returns a *ValidationError otherwise.
func WithMaxInflatedBytes(n int64) AEOption {
	return func(c *aeConfig) {
		c.maxInflatedBytes = n
		c.maxInflatedBytesSet = true
	}
}

// WithMaxDecompressedPixelData sets the largest native pixel data, in bytes for one instance, that
// this AE produces when a send decompresses lossless pixel data for a peer that accepted no
// presentation context with its transfer syntax (default 256 MiB). It applies to Association.Store
// and to the C-GET and C-MOVE sub-operations of a Server of this AE. The check uses the Image Pixel
// attributes and runs before any frame is decoded. A send over the limit fails as a send without a
// decoder does: the *AssociationError holds a *dicom.LimitExceededError, and a retrieve counts one
// failed sub-operation. A send in the declared transfer syntax has no such limit.
//
// A small compressed instance can describe a large frame, so this limit bounds the native pixel
// data that one send holds. A decoder also uses working memory of its own for the frame it decodes.
// Each concurrent send can hold one decompressed instance. n must be greater than zero; NewAE
// returns a *ValidationError otherwise.
func WithMaxDecompressedPixelData(n int64) AEOption {
	return func(c *aeConfig) {
		c.maxDecompressedBytes = n
		c.maxDecompressedBytesSet = true
	}
}

// dicomDefaultMaxInflatedBytes mirrors the dicom package's default inflated-size bound for a Deflated
// data set. A message limit is derived as the inflated limit only when it is lower, so setting
// WithMaxMessageBytes can tighten that bound but never loosen it.
const dicomDefaultMaxInflatedBytes int64 = 4 << 30

// resolveLimits validates the receive limits a caller set and builds the receiveLimits every
// association of the AE copies. It checks after all options are applied, so option order does not
// matter.
func (c *aeConfig) resolveLimits() error {
	if c.maxElementLenSet && c.maxElementLen == 0 {
		return &ValidationError{Detail: "maximum element length must be greater than zero"}
	}
	if c.maxMessageBytesSet && c.maxMessageBytes <= 0 {
		return &ValidationError{Detail: "maximum message size must be greater than zero"}
	}
	// dicom.WithMaxInflatedBytes treats a non-positive value as unbounded, so it is refused here.
	if c.maxInflatedBytesSet && c.maxInflatedBytes <= 0 {
		return &ValidationError{Detail: "maximum inflated size must be greater than zero"}
	}
	if c.maxDecompressedBytesSet && c.maxDecompressedBytes <= 0 {
		return &ValidationError{Detail: "maximum decompressed pixel data size must be greater than zero"}
	}
	limits := defaultReceiveLimits()
	if c.maxDecompressedBytesSet {
		limits.maxDecompressedBytes = c.maxDecompressedBytes
	}
	if c.maxMessageBytesSet {
		limits.maxMessageBytes = c.maxMessageBytes
	}
	if c.maxElementLenSet {
		if int64(c.maxElementLen) > limits.maxMessageBytes {
			return &ValidationError{Detail: fmt.Sprintf(
				"maximum element length %d exceeds the maximum message size %d",
				c.maxElementLen, limits.maxMessageBytes)}
		}
		limits.readOpts = append(limits.readOpts, dicom.WithMaxElementLen(c.maxElementLen))
	}
	switch {
	case c.maxInflatedBytesSet:
		limits.readOpts = append(limits.readOpts, dicom.WithMaxInflatedBytes(c.maxInflatedBytes))
	case c.maxMessageBytesSet && c.maxMessageBytes < dicomDefaultMaxInflatedBytes:
		limits.readOpts = append(limits.readOpts, dicom.WithMaxInflatedBytes(c.maxMessageBytes))
	}
	c.limits = limits
	return nil
}

// AE is a local DICOM Application Entity: the factory for outbound associations (SCU) and
// inbound listeners (SCP). It carries no global mutable state; every knob is per-AE and set
// with functional options. Safe for concurrent use (the config is immutable after NewAE).
type AE struct {
	title AETitle
	cfg   aeConfig
}

// NewAE constructs an AE with the given local AE Title and options. Zero options yield the
// pynetdicom-default timeouts and a 16382-byte maximum PDU length. It returns a typed
// *ValidationError if the title is not a conformant AE Title.
func NewAE(title AETitle, opts ...AEOption) (*AE, error) {
	if _, err := ParseAETitle(string(title)); err != nil {
		return nil, err
	}
	cfg := aeConfig{
		acseTimeout:    defaultACSETimeout,
		dimseTimeout:   defaultDIMSETimeout,
		networkTimeout: defaultNetworkTimeout,
		maxPDULength:   defaultMaxPDULength,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	if err := cfg.resolveLimits(); err != nil {
		return nil, err
	}
	return &AE{title: title, cfg: cfg}, nil
}

// Title returns the local AE Title.
func (ae *AE) Title() AETitle { return ae.title }

// config returns the resolved configuration (internal; used by Associate and Server).
func (ae *AE) config() aeConfig { return ae.cfg }

// tlsConfigWithFloor returns a clone of the AE's TLS config with the minimum protocol version
// clamped up to TLS 1.2, or nil when the AE has no TLS config. Cloning keeps the caller's config
// immutable and gives each transport its own copy to adjust per-connection (e.g. the SCU sets
// ServerName). Any MinVersion below 1.2 — unset (0) or a pinned 1.0/1.1 — is raised to 1.2 so the
// public "TLS 1.2+" contract holds regardless of what the caller supplied; a caller-pinned HIGHER
// floor (e.g. 1.3) is preserved. The 1.2 floor still prefers 1.3 automatically: Go negotiates the
// highest version both sides support.
func (c aeConfig) tlsConfigWithFloor() *tls.Config {
	if c.tlsConfig == nil {
		return nil
	}
	cfg := c.tlsConfig.Clone()
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	return cfg
}
