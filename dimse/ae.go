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

	// maxElementLen and maxMessageBytes hold the receive limits a caller set; the matching *Set flag
	// is false when the option was not given, so NewAE validates only what the caller asked for.
	maxElementLen      uint32
	maxElementLenSet   bool
	maxMessageBytes    int
	maxMessageBytesSet bool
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
// value is allocated, and the association ends. For encapsulated pixel data the limit applies to the
// whole fragment stream, not to each fragment.
//
// The check runs when the data set is decoded, after the whole message has been received, so this
// limit does not bound the memory a message holds while it arrives: WithMaxMessageBytes does. Set
// both to bound a small receiver. Raising this limit lets the decoder copy a larger value out of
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

// WithMaxMessageBytes sets the largest reassembled DIMSE message, command set plus data set in bytes,
// that this AE accepts (default 2 GiB). It applies to every message the AE receives, on its Server
// and on its outbound associations. A peer that sends more is refused before the extra bytes are
// stored, and the association ends. This is the limit that bounds received memory.
//
// Lower it to bound a small receiver. Raising it is a memory decision: a message up to n bytes is held
// in memory and then decoded into a copy, so one in-flight message can use at least twice n, plus
// buffer-growth slack. Each concurrent association can hold one such message. n must be greater than
// zero, and no smaller than an element limit set with WithMaxElementLen; NewAE returns a
// *ValidationError otherwise. A message limit set below the default element limit needs no
// WithMaxElementLen: the message limit then bounds every element too.
func WithMaxMessageBytes(n int) AEOption {
	return func(c *aeConfig) {
		c.maxMessageBytes = n
		c.maxMessageBytesSet = true
	}
}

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
	limits := defaultReceiveLimits()
	if c.maxMessageBytesSet {
		limits.maxMessageBytes = c.maxMessageBytes
	}
	if c.maxElementLenSet {
		if int64(c.maxElementLen) > int64(limits.maxMessageBytes) {
			return &ValidationError{Detail: fmt.Sprintf(
				"maximum element length %d exceeds the maximum message size %d",
				c.maxElementLen, limits.maxMessageBytes)}
		}
		limits.readOpts = []dicom.ReadOption{dicom.WithMaxElementLen(c.maxElementLen)}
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
