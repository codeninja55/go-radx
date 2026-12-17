# Spec Delta

## Purpose

Lets an operator send DICOM files to a peer over C-STORE with the `radx store` command, with each file in the encoding
that the operator chose.

## ADDED Requirements

### Requirement: radx store sends a compressed file unchanged by default

When the operator does not pass `--transcode-to`, `radx store` SHALL declare the transfer syntax of the File Meta
Information of each file. For a file with compressed pixel data, the command SHALL propose a dedicated presentation
context for the SOP Class and the transfer syntax of that file, and SHALL send the file in that transfer syntax. A
file with an uncompressed transfer syntax goes in an accepted uncompressed presentation context, as before this
change.

#### Scenario: JPEG 2000 file to a peer that accepts JPEG 2000

- **WHEN** the operator stores a JPEG 2000 Lossless file with no `--transcode-to`, and the peer accepts JPEG 2000
  Lossless for its SOP Class
- **THEN** the command reports the file as stored
- **AND** the encapsulated pixel data that the peer receives is byte-identical to the encapsulated pixel data of the
  file

#### Scenario: Mixed batch on one association

- **WHEN** the operator stores one uncompressed file and one JPEG-LS Lossless file with one worker
- **THEN** the command opens one association that proposes the Storage preset and one dedicated presentation context
- **AND** the command reports both files as stored

#### Scenario: Uncompressed batch proposes the preset only

- **WHEN** the operator stores only uncompressed files
- **THEN** the association proposes the same presentation contexts as before this change

### Requirement: radx store decompresses a lossless file for a peer that refuses its transfer syntax

When the peer accepted no presentation context that matches a lossless compressed file, `radx store` SHALL send the
file decompressed in an accepted uncompressed presentation context. Each per-file result SHALL name the transfer
syntax in use for the send.

#### Scenario: Peer accepts uncompressed transfer syntaxes only, lossless file

- **WHEN** the operator stores an RLE Lossless file with no `--transcode-to`, and the peer accepts only uncompressed
  transfer syntaxes
- **THEN** the peer receives the file with native pixel data
- **AND** the per-file result reports success and names the uncompressed transfer syntax

### Requirement: radx store reports a refused transfer syntax per file and does not decompress lossy data

When the peer accepted no presentation context that matches a lossy compressed file, `radx store` SHALL report that
file as a failure, SHALL name the transfer syntax and `--transcode-to` in the message, and SHALL NOT decompress the
file. A lossless file that the build cannot decompress SHALL fail with a message that names the cause. The
other files of the batch SHALL follow the existing `--continue-on-error` rule.

#### Scenario: Peer accepts uncompressed transfer syntaxes only

- **WHEN** the operator stores a JPEG Extended file with no `--transcode-to`, and the peer accepts only
  uncompressed transfer syntaxes
- **THEN** the command reports the file as a failure whose message names JPEG Extended and `--transcode-to`
- **AND** the peer receives no C-STORE for that file
- **AND** the command exits with the exit code of a network failure

### Requirement: --transcode-to stays the explicit request to decompress

When the operator passes `--transcode-to` with an uncompressed target, `radx store` SHALL decompress each compressed
file to that target before the send, as before this change. An encapsulated target SHALL stay a usage error.

#### Scenario: Decompress on request

- **WHEN** the operator stores a JPEG 2000 Lossless file with `--transcode-to` set to Explicit VR Little Endian, in a
  build that has the JPEG 2000 codec
- **THEN** the peer receives the file in an uncompressed presentation context with native pixel data
- **AND** the association proposes no dedicated presentation context for that file

### Requirement: radx store stops before any send when the batch needs too many presentation contexts

`radx store` SHALL find the distinct (SOP Class, compressed transfer syntax) pairs of the batch before it opens an
association. When the Storage preset, those pairs, and one uncompressed context for each SOP Class of a pair outside
the preset together exceed 128 presentation contexts, the command SHALL stop with a usage error and SHALL send no file.

#### Scenario: More than 92 distinct compressed pairs

- **WHEN** the batch holds files with 93 distinct (SOP Class, compressed transfer syntax) pairs
- **THEN** the command exits with a usage error that states the limit
- **AND** the command opens no association

#### Scenario: A file that cannot be read does not stop the scan

- **WHEN** one file of the batch is not a readable DICOM file, and the command runs with `--continue-on-error`
- **THEN** the command reports that file as a per-file failure, as before this change
- **AND** the command sends the other files
