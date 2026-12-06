# DICOMweb parity matrix

This matrix compares the `dicomweb` package (client and embeddable server) and the `radx serve` DICOMweb role
against two references: the documented public surface of the Python
[dicomweb-client](https://dicomweb-client.readthedocs.io/en/latest/package.html) (ImagingDataCommons), and the
full transaction and resource set of DICOM PS3.18 (Web Services). PS3.18 is the ceiling: every service the
standard defines is enumerated, including the ones the package deliberately defers. The companion conformance
statement is [`../dicomweb.md`](../dicomweb.md); this matrix verifies its claims against code.

Status legend: MET (implemented with evidence), PARTIAL (implemented with a material limitation),
NOT-MET (absent), N-A (not applicable). Size estimates for non-MET rows: S (days), M (1-2 weeks), L (multi-week).

## Summary

Across 75 rows: 48 MET, 7 PARTIAL, 18 NOT-MET, 2 N-A.

The shipped core — QIDO-RS search (all six resource paths, full PS3.4 matching semantics), WADO-RS retrieval
(study/series/instance/metadata/frames/bulkdata), and STOW-RS storage (both body variants server-side) — is at
or above dicomweb-client parity on the transactions it implements, with stronger PHI hygiene, origin-scoped
credentials, and an AWS SigV4 adapter dicomweb-client lacks. The `application/dicom+xml` Native DICOM Model metadata
media type (client and server) and the WADO-URI legacy URI service (`application/dicom` retrieve) now ship; their
remaining edges (STOW XML bodies, WADO-URI rendered formats) are folded into the gap list below. The gaps are whole
PS3.18 services and the rendered/consumer-format surface:

1. UPS-RS Worklist Service, all 11 transactions, client and server (PS3.18 §11) — L
2. Rendered resources (instance/series/frames `/rendered`, server-side rendering to JPEG/PNG; WADO-URI rendered
   `contentType`s, §9.5) — L
3. Server-side transcoding: the negotiation seam exists but no pixel-data transcoders ship — L
4. Non-Patient Instance Service (PS3.18 §12) — L
5. Notifications / WebSocket event channel (PS3.18 §8.10) — L
6. Thumbnail resources (`/thumbnail` at every level) — M
7. Pixel data resources of Table 10.1-1 — M
8. `application/dicom+xml` STOW-RS store bodies (metadata retrieval ships; STOW XML body still unparsed) — M
9. STOW-RS metadata + bulkdata variant on the client (server accepts it; client posts whole objects) — M

## dicomweb-client parity (client-side)

Reference: dicomweb-client package API (readthedocs, fetched 2026-06-10). Rows cover `DICOMwebClient`,
`DICOMfileClient`, session utilities, and the CLI.

| Feature | Reference anchor | Status | go-radx evidence | Size | Notes |
|---|---|---|---|---|---|
| Client construction (base URL, custom HTTP transport, headers) | `DICOMwebClient.__init__` | MET | `dicomweb/client.go:149` `NewClient`; `WithHTTPClient` (:60), `WithRoundTripper` (`auth.go:32`) | - | Custom headers via a caller RoundTripper |
| Per-service URL prefixes (`qido/wado/stow/delete_url_prefix`) | `DICOMwebClient.__init__` | NOT-MET | single `baseURL` only (`client.go:149`) | S | Rarely needed; most origins share one base path |
| Streaming / `chunk_size`, `set_chunk_size` | `DICOMwebClient.set_chunk_size` | PARTIAL | streaming iterators (`client_retrieve.go:22,29`); `WithMaxResponseBytes` (`client.go:72`) | S | Reads stream and are bounded; no chunked-transfer control on store |
| HTTP retry (`set_http_retry_params`) | `DICOMwebClient.set_http_retry_params` | MET | `dicomweb/retry.go` `WithRetry`/`RetryPolicy`: opt-in bounded exponential backoff for idempotent GET/OPTIONS only, retries transport errors and 5xx/429, honours Retry-After on 429/503 (refusing a delay beyond MaxBackoff), context-aware; layered outside the credential transport so a retry re-authenticates; tests `retry_test.go` | - | Default off (single-attempt behaviour unchanged); STOW POST never replayed |
| `search_for_studies` | QIDO-RS study query | MET | `dicomweb/qido_client.go:49` `SearchStudies` | - | |
| `search_for_series` | QIDO-RS series query | MET | `qido_client.go:56` `SearchSeries` (with or without study scope) | - | |
| `search_for_instances` | QIDO-RS instance query | MET | `qido_client.go:67` `SearchInstances` | - | |
| Search params: `fuzzymatching`, `limit`, `offset`, `fields`, `search_filters` | search method params | MET | `qido_client.go:21` `SearchQuery` (Fuzzy, Limit, Offset, IncludeFields, IncludeAll, Match) | - | Query string stripped from errors (PHI) |
| Auto-pagination (`get_remaining`) | search method params | MET | `qido_client.go` `SearchStudiesAll`/`SearchSeriesAll`/`SearchInstancesAll`: offset/limit walk; continues on the Warning: 299 additional-results signal (PS3.18 §10.6.1.4, parsed quote-aware per warning element and only for the additional-results semantic — an unrelated 299 never forces a page) or a full page; with a Limit stops on a short unwarned page, without one walks to an empty page (get_remaining semantics); aborts with a typed error on a non-advancing page (offset-ignoring origin); bounded by maxPages with a truncation error, context-aware; single-shot `SearchStudiesPage`/`SearchSeriesPage`/`SearchInstancesPage` surface the truncation signal for manual paging; tests `qido_pagination_test.go` | - | Mirrors `fhir/rest.SearchAll`'s bounded-accumulate shape; manual Limit/Offset paging unchanged |
| `retrieve_study` / `iter_study` | WADO-RS study retrieve | MET | `client_retrieve.go:22` `RetrieveStudy` (iterator); `:64` `RetrieveStudyObjects` (byte-preserving) | - | Iterator-first design covers both Python forms |
| `retrieve_series` / `iter_series` | WADO-RS series retrieve | MET | `client_retrieve.go:29` `RetrieveSeries`; `:71` `RetrieveSeriesObjects` | - | |
| `retrieve_instance` | WADO-RS instance retrieve | MET | `dicomweb/client.go:426` `RetrieveInstance`; `:441` `RetrieveInstanceObject` | - | Object form preserves origin transfer syntax byte-for-byte |
| `retrieve_study/series/instance_metadata` | WADO-RS metadata | MET | `client_retrieve.go:156` `RetrieveMetadata` (JSON, all three levels); `RetrieveMetadataXML` (Native DICOM Model) | - | Both `application/dicom+json` and `application/dicom+xml` |
| `retrieve_instance_frames` / `iter_instance_frames` | WADO-RS frames | MET | `client_retrieve.go:186` `RetrieveFrames` (1-based) | - | `application/octet-stream` parts only |
| Per-call `media_types` (incl. transfer-syntax UID pairs) | retrieve method params | PARTIAL | client-level `WithTransferSyntaxes` (`client.go:78`) drives the Accept header | M | No per-call media type; no consumer-format (image/jpeg) Accept |
| `retrieve_bulkdata` (by URL) | WADO-RS bulkdata | MET | `client_retrieve.go:196` `RetrieveBulkData`; `:222` `ResolveBulkDataURI`; `bulkdata.go` `BulkDataURIs` | - | Origin-scoped: foreign-host URIs blocked unless allowlisted (`client.go:98,108`) |
| `byte_range` on bulkdata retrieval | `retrieve_bulkdata(byte_range=...)` | MET | `client_retrieve.go` `ResolveBulkDataURIRange`/`ByteRange` (inclusive `bytes=start-end` incl. `bytes=0-0`; nil End is the explicit open-ended `bytes=start-`, mirroring the reference's omitted tuple end); accepts multipart or raw octet-stream bodies on a rangeful 206/200 and tolerates a 200 full-body answer per the reference semantics; negative or inverted ranges rejected before the wire; tests `bulkdata_range_test.go` | - | Client-only: the embeddable server ignores Range and answers 200 with the full value (valid per RFC 9110); a rangeless fetch still refuses a stray 206 and requires multipart framing |
| `retrieve_instance_rendered` | WADO-RS rendered | NOT-MET | no rendered path in `dicomweb/` | L | Deferred in conformance v1 (`../dicomweb.md` out-of-scope) |
| `retrieve_series_rendered` | WADO-RS rendered | NOT-MET | none | L | |
| `retrieve_instance_frames_rendered` | WADO-RS rendered frames | NOT-MET | none | L | |
| `store_instances` (optionally to a study) | STOW-RS store | MET | `client.go:259` `Store`; `:271` `StoreToStudy`; `:288` `StoreFiles` (per-file transfer syntax); `:306` `StoreEncoded` (pre-encoded Part 10); fail-closed `*StoreError` on 202/409; tests `store_files_test.go` (`TestStoreFilesKeepsCompressedTransferSyntax`, `TestStoreEncodedPostsBytesVerbatim`), `store_conflict_test.go` (`TestStoreKeepsStatusWhenFailureBodyIsNotAStoreResponse`) | - | Stricter than dicomweb-client: partial store is an error. A 202/409 body that is not a store response returns a nil response and a `*StoreError` carrying the HTTP status |
| `delete_study/series/instance` | non-standard delete | NOT-MET | no DELETE in `dicomweb/` | S | Not a PS3.18 transaction; vendor extension (Orthanc, Google) |
| `DICOMfileClient` (same API over local Part 10 files) | `DICOMfileClient` | NOT-MET | none | L | Nearest substitute: embeddable `dicomweb.Server` + `server/filestore.go` |
| `lookup_keyword` / `lookup_tag` | static helpers | MET | `dicom/dictionary.go:51` `LookupKeyword`; entry `Keyword` field (`dictionary.go:9`) for the reverse | - | Lives in the `dicom` package, not `dicomweb` |
| Session from username/password | `create_session_from_user_pass` | MET | `dicomweb/auth.go:39` `WithBasicAuth` (origin-scoped) | - | |
| Session from auth object / token | `create_session_from_auth` | MET | `auth.go:32` `WithRoundTripper`; `:54` `WithTokenSource`; `client.go:67` `WithBearerToken` | - | OAuth2 refresh handled by the token source |
| Session from GCP credentials | `create_session_from_gcp_credentials` | MET | `dicomweb/auth/gcp` `TokenSource` (ADC, cloud-platform scope); tested in `gcp_test.go` | - | go-radx adds AWS SigV4 (`dicomweb/auth/aws`), absent in dicomweb-client |
| Certificates on the session (`add_certs_to_session`) | session_utils | PARTIAL | `auth.go:73` `WithClientCertificate` (mTLS) | S | Custom CA bundle only via a caller-built `WithHTTPClient` |
| CLI: search / retrieve / store | `dicomweb_client` CLI | MET | `cmd/radx/internal/command/dicomweb.go` (`qido`, `wado` incl. `--metadata`, `stow`) | - | No rendered/delete CLI verbs (features absent) |
| `configure_logging` | logging helper | N-A | library logs via injected logger; PHI-free policy | - | Different design intent, not a gap |

## PS3.18 transaction table — client support

References: PS3.18 §8 (common), §9 (URI Service), §10 (Studies Service, Table 10.1-1: 28 resources incl.
metadata, bulkdata, pixel data, rendered, thumbnail variants), §11 (Worklist Service / UPS-RS), §12
(Non-Patient Instance Service). Fetched from dicom.nema.org 2026-06-10.

| Transaction / capability | Reference anchor | Status | go-radx evidence | Size | Notes |
|---|---|---|---|---|---|
| Retrieve Capabilities (`OPTIONS /`) | §8.9 | MET | `capabilities_client.go` `Client.Capabilities` (OPTIONS on the service root, Accept `application/vnd.sun.wadl+xml`); parses the WADL description minimally (resources, methods, media types, nested resources flattened, depth-capped); tests `capabilities_test.go` (`TestClientCapabilitiesRoundTrip`, `TestClientCapabilitiesParsesNestedResources`, `TestClientCapabilitiesFailsClosed`) | - | Minimal WADL view, not a full WADL model; non-200 and non-XML answers are typed errors |
| Search studies | §10.6, `/studies` | MET | `qido_client.go:49` | - | |
| Search series (incl. `/studies/{s}/series`) | §10.6 | MET | `qido_client.go:56` | - | |
| Search instances (all three paths) | §10.6 | MET | `qido_client.go:67` | - | |
| Retrieve study | §10.4, `/studies/{s}` | MET | `client_retrieve.go:22` | - | Streaming multipart of `application/dicom` |
| Retrieve series | §10.4 | MET | `client_retrieve.go:29` | - | |
| Retrieve instance | §10.4 | MET | `client.go:426` | - | |
| Retrieve metadata (study/series/instance) | §10.4, `.../metadata` | MET | `client_retrieve.go:156` (JSON), `RetrieveMetadataXML` (XML) | - | Both `application/dicom+json` and `application/dicom+xml` Accept |
| Retrieve frames | §10.4, `.../frames/{list}` | MET | `client_retrieve.go:186` | - | Octet-stream parts; no consumer media types |
| Retrieve bulkdata | §10.4, `.../bulkdata` | MET | `client_retrieve.go:196,222`; ranged retrieval via `ResolveBulkDataURIRange` | - | Range requests supported on the URI-based resolver |
| Retrieve pixel data resources | Table 10.1-1 pixel data | NOT-MET | none (`pixeldata` appears only in path redaction, `client.go:612`) | M | |
| Retrieve rendered (study/series/instance/frames, incl. volumetric) | §10.4 rendered | NOT-MET | none | L | |
| Retrieve thumbnail (every level) | §10.4 thumbnail | NOT-MET | none | M | |
| Store instances (`POST /studies[/{s}]`) | §10.5 | MET | `client.go:259,271` (`Store`), `:288,294` (`StoreFiles`), `:306,312` (`StoreEncoded`); status mapping per §10.5.3 (`client.go:392`) | - | `StoreFiles` sends each file in its File Meta transfer syntax, so a compressed instance is stored unchanged; `Store` re-encodes as Explicit VR LE |
| Store metadata + bulkdata variant (client body) | §10.5 | NOT-MET | client encodes whole objects only (`client.go:321` `store`, `:357` `storeObjects`) | M | Server side accepts both variants |
| Transfer-syntax negotiation in Accept | §8.7.3.5.2 | MET | `client.go:78` `WithTransferSyntaxes` -> `acceptInstances` (`client_retrieve.go:104`) | - | |
| `application/dicom+xml` media type | §8.7.3 / Annex A | MET | `xml.go` `MarshalXML`/`UnmarshalXML` (PS3.19 Native DICOM Model); metadata negotiation `negotiation.go` `negotiateMetadataFormat`; client `RetrieveMetadataXML` | - | Metadata retrieval, client and server; STOW XML body still deferred |
| URI Service (WADO-URI) retrieve | §9, `?requestType=WADO` | PARTIAL | `wadouri_client.go` `WADORetrieveInstance`/`WADORetrieveInstanceObject` | - | `contentType=application/dicom` single-instance retrieve; rendered `image/*` out of scope (§9.5) |
| Worklist Service (UPS-RS), all transactions | §11 | NOT-MET | none | L | DIMSE Modality Worklist is the worklist surface today |
| Notifications (WebSocket event channel) | §8.10 / §11 | NOT-MET | none | L | Depends on UPS-RS |
| Non-Patient Instance Service | §12 | NOT-MET | none | L | Hanging protocols, color palettes, implant templates |

## PS3.18 transaction table — server support

Two server surfaces exist: the embeddable `dicomweb.Server` (library) and the `radx serve` DICOMweb role
(`server/role_dicomweb.go`), which wires the library server over the shared object store and catalogue. Where
they differ, status reflects the library and the daemon gap is noted.

| Transaction / capability | Reference anchor | Status | go-radx evidence | Size | Notes |
|---|---|---|---|---|---|
| Retrieve Capabilities (`OPTIONS /`) | §8.9 | PARTIAL | `server.go` routes `OPTIONS` on the service root to `capabilities.go` `handleCapabilities`: a WADL document (`application/vnd.sun.wadl+xml`, the PS3.18 §8.9 normative format) derived from the mounted backends, so an unrouted transaction is never advertised; negotiated fail-closed (406); tests `capabilities_test.go` (`TestServerCapabilitiesDescribesMountedServices`, `TestServerCapabilitiesOmitsUnmountedServices`, `TestServerCapabilitiesNegotiatesWADL`) | S | Pragmatic WADL subset: resources, methods, representation media types only — no query-parameter enumeration, WADO-URI not described; OPTIONS off the root stays 501 |
| Search studies/series/instances (all six resource paths) | §10.6 | MET | `server.go:266,270` routing; `qido_server.go:69`; daemon: `role_dicomweb.go:103` `QueryBackend` | - | |
| Matching semantics (single, wildcard, UID list, range, universal, fuzzy PN) | PS3.4 C.2.2.2 | MET | `dicomweb/qido_match.go`; tests `qido_test.go` | - | Fuzzy is substring, not phonetic (documented) |
| `includefield` + default return attributes | §10.6, Tables 10.6.1-5/-5a/-5b | MET | `qido.go:114,196` | - | Unresolvable attribute rejected, not dropped |
| `limit`/`offset` + Warning 299 on truncation | §10.6.1.4 | MET | `qido_server.go:113,131`; cap via `WithMaxQueryResults` (`server.go:77`) | - | |
| Retrieve instance | §10.4 | MET | `server.go:557` `handleRetrieveInstance`; daemon: `role_dicomweb.go:193` | - | |
| Retrieve study | §10.4 | MET | library: `retrieve.go:98` via optional `StudyRetriever` (:56); daemon: `role_dicomweb.go:219` `RetrieveStudy`; `TestDaemonDICOMwebRetrievalRoutes` (`daemon_roles_test.go`) | - | Daemon enumerates the study through the Catalogue and fetches from the ObjectStore |
| Retrieve series | §10.4 | MET | library: `retrieve.go:123` via `SeriesRetriever` (:61); daemon: `role_dicomweb.go:226` `RetrieveSeries` | - | |
| Retrieve metadata | §10.4.1.1.5 | MET | library: `retrieve.go:208` via `MetadataRetriever` (:76); BulkDataURI emission per instance; daemon: `role_dicomweb.go:260` `RetrieveMetadata` | - | JSON only |
| Retrieve frames | §10.4 | MET | library: `retrieve.go:292` via `FrameRetriever` (:83); daemon: `role_dicomweb.go:280` `RetrieveFrames` (native frame slicing via `dicom.PixelData`) | - | |
| Retrieve bulkdata | §10.4 | MET | library: `retrieve.go:340` `handleRetrieveBulkData` plus `resolveBulkDataLocator` (:399); daemon: `role_dicomweb.go:337` `RetrieveBulkData` | - | A locator-suffixed URI (the form metadata emits) returns exactly the referenced attribute, top-level and nested sequence paths alike, via the base `RetrieveBackend` (no optional interface needed); the bare `.../bulkdata` sub-resource returns every binary value through `BulkDataRetriever` (:97); an unresolvable locator answers 404, never wrong bytes |
| Transfer-syntax negotiation (passthrough / transcode / 406) | §8.7.3.3 | MET | `negotiation.go:168` `negotiateRetrieveTransferSyntax`; `StoredInstanceRetriever` (`retrieve.go:69`); tests `negotiation_test.go` | - | Wildcard never transcodes; unservable syntax answers 406 |
| Pixel-data transcoding (shipped transcoders) | §8.7.3.5.2 | NOT-MET | seam exists; no transcoders registered (`instance.go:184` `encodeRetrievedInstance`, `../dicomweb.md`) | L | Honest 406 today; a deployment may supply transcoders |
| Store whole-object (`type="application/dicom"`) | §10.5 | MET | `server.go:372` `storeDICOMParts`; optional `InstanceStoreBackend` (`store.go:59`) receives the `PostedInstance` (`store.go:35`); daemon: `role_dicomweb.go:101`; tests `posted_instance_test.go` (`TestServerHandsBackendThePostedObject`, `TestServerRefusesPostedObjectThatReadsTwoWays`, `TestServerRefusesMultiValuedIdentityForDataSetBackend`) | - | Study-constrained target enforced (0xC120 rejection). An `InstanceStoreBackend` gets the posted Part 10 bytes and transfer syntax; an instance another reader could take for a different object is refused 0xC000 while the rest of the request is stored. The daemon implements only `StoreBackend` |
| Store metadata + bulkdata (`type="application/dicom+json"`) | §10.5 | MET | `server.go:466` `storeMetadataBulkData`; reference resolution fail-closed | - | |
| Store response document (Referenced/Failed SOP seq, Retrieve URLs, 200/202/409) | §10.5.3 | MET | `dicomweb/store_response.go`; `server.go:515` `writeStoreResponse`; `WithStoreRetrieveURLBase` (`server.go:104`) | - | Warning Reason via `WarnableStoreBackend` |
| Failure/Warning reason codes | §10.5.3.1 | MET | code table in `store_response.go` / `store.go`; `FailureReasonError` | - | Unregistered codes rendered as hex, never dropped |
| Rendered / thumbnail / pixel data resources | §10.4, Table 10.1-1 | NOT-MET | none | L | |
| `application/dicom+xml` (responses, STOW bodies) | Annex A | PARTIAL | metadata responses MET (`retrieve.go` `writeMetadataXML`, `xml.go`); STOW XML body still unparsed (`server.go:343`) | M | Native DICOM Model metadata served; STOW `type="application/dicom+xml"` body deferred |
| URI Service (WADO-URI) | §9 | PARTIAL | `wadouri.go` `handleWADOURI` (`?requestType=WADO`, `contentType=application/dicom`) | - | Single-instance `application/dicom` retrieve; rendered `contentType` answered 406 (§9.5 out of scope) |
| Worklist Service (UPS-RS) | §11 | NOT-MET | none | L | |
| Notifications (WebSocket) | §8.10 | NOT-MET | none | L | |
| Non-Patient Instance Service | §12 | NOT-MET | none | L | |
| Delete (vendor extension) | not in PS3.18 | N-A | none | - | Non-standard; listed only because dicomweb-client exposes it |

Security posture (verified, not gaps): the daemon binds loopback by default and refuses a non-loopback bind
without explicit opt-in (`server/bind.go:8`, `ErrInsecureBind`); client TLS verification is on by default with
`WithInsecureSkipVerify` as an explicit opt-in (`client.go:119-136`); credentials are origin-scoped
(`auth.go`); QIDO query strings and resource UIDs are redacted from errors and logs. Five fuzz targets cover
the trust-boundary parsers (`parser_fuzz_test.go`: 3, `qido_fuzz_test.go`: 2).

## Methodology

- Date: 2026-06-10. go-radx at `main` (fdf7b54).
- dicomweb-client surface: Context7 (`/imagingdatacommons/dicomweb-client`, source reputation High) plus the
  readthedocs package API page (en/latest). Version pin of the docs not stated on the page; the surface
  matches the 0.5x series.
- PS3.18: dicom.nema.org current edition, chunked HTML — chapter 9 (URI Service), chapter 10 (Studies
  Service, Table 10.1-1), chapter 11 (Worklist Service), section 8.9 (Capabilities). The full per-transaction
  requirement tables of §10.2-10.6 and §11.2-11.11 were not fetched in full; transaction enumeration for UPS-RS
  is from the §11 resource table plus the standard's structure, so per-transaction nuances (e.g. UPS state
  machine details) are summarized, not audited line-by-line.
- go-radx evidence: read/grepped `dicomweb/` and `server/role_dicomweb.go`; `docs/conformance/dicomweb.md`
  used as a map and spot-verified against code (routing, backends, negotiation, store response, auth options,
  CLI). No code was modified and no tests were run for this audit; "tested in" claims cite test files present
  in the tree, not executions performed here.
- Unverified areas: interop tests (`dicomweb/integration`, Orthanc-gated) were not executed; Table 10.1-1's
  exact 28-resource enumeration (pixel data and volumetric rendered variants) relies on a summarized fetch of
  chapter 10 rather than the raw table; dicomweb-client behavioural details beyond its documented signatures
  (e.g. exact retry semantics) were not exercised.
