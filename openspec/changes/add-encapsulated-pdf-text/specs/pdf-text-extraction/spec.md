# Spec Delta

## Purpose

Lets a caller extract the text of a PDF document page by page, with limits on the resources that the document can use,
and with a report of the pages and characters that have no reliable text.

## ADDED Requirements

### Requirement: Text is returned for each page

The module SHALL return one result for each page of a PDF, in page order. Each result SHALL hold the page number, the
text of the page, and a page status. Lines SHALL be separated by LF. The result of a document SHALL hold the name and
version of the engine.

#### Scenario: Engine is named

- **WHEN** an extraction succeeds
- **THEN** the result holds a non-empty engine name and version

#### Scenario: One page cannot be read

- **WHEN** a PDF opens and the content of its second page cannot be read
- **THEN** the result holds the text of the other pages
- **AND** the second page has the status "unreadable"

#### Scenario: Two pages with text

- **WHEN** a PDF has two pages and each page has text
- **THEN** the result has two pages, numbered 1 and 2
- **AND** each page has its text and the status "text"

#### Scenario: Two lines on one page

- **WHEN** a page shows two lines of text
- **THEN** the page text holds the two lines with one LF between them

#### Scenario: Compressed content

- **WHEN** the content of a page is compressed with the Flate filter
- **THEN** the page text equals the text of the same page without compression

#### Scenario: One NULL byte follows the document

- **WHEN** the input is a PDF followed by one NULL byte
- **THEN** the result equals the result for the PDF without that byte

### Requirement: A page without text is reported

The module SHALL report the status "no text" for a page that has no text, for example a page that is one scanned image.
It SHALL NOT run character recognition.

#### Scenario: Page holds only a drawing

- **WHEN** a page holds a filled shape and no text
- **THEN** the page text is empty and the status is "no text"

### Requirement: A character that cannot be decoded is not guessed

The module SHALL NOT return a character that the engine marks as not decodable. Where the engine reports such
characters, the module SHALL put U+FFFD in their place, the page result SHALL hold their count, and the page status
SHALL be "partial". The module SHALL remove control characters other than LF and TAB from the text and count them in the
same way.

#### Scenario: Engine returns a control character

- **WHEN** the engine returns text that holds the character U+0003
- **THEN** the page text does not hold it
- **AND** the page reports a count of 1 and the status "partial"

#### Scenario: Font has no Unicode map

- **WHEN** the text of a page uses a font whose characters have no Unicode mapping
- **THEN** each of those characters is U+FFFD in the page text
- **AND** the page reports their count and the status "partial"

#### Scenario: All characters have a mapping

- **WHEN** each character of a page has a Unicode mapping
- **THEN** the count is 0 and the status is "text"

### Requirement: Input that is not a readable PDF is a typed error

The module SHALL return an error that matches `ErrNotPDF` for input that the engine cannot open as a PDF. It SHALL NOT
panic.

#### Scenario: Empty input

- **WHEN** the input has no bytes
- **THEN** the error matches `ErrNotPDF`

#### Scenario: Input is not a PDF

- **WHEN** the input is text that is not a PDF
- **THEN** the error matches `ErrNotPDF`

#### Scenario: PDF is cut where it cannot be read

- **WHEN** the input is a generated PDF that is cut before its first object ends
- **THEN** the error matches `ErrNotPDF`

### Requirement: An encrypted PDF needs its password

The module SHALL read a PDF that has an owner password and no user password. For a PDF that has a user password, the
module SHALL return an error that matches `ErrPasswordRequired` when the caller gives none, and an error that matches
`ErrWrongPassword` when the given password does not open it. The
password SHALL NOT appear in an error.

#### Scenario: Owner password only

- **WHEN** a PDF has an owner password and no user password
- **THEN** the result holds the text of each page

#### Scenario: User password, none given

- **WHEN** a PDF has a user password and the caller gives none
- **THEN** the error matches `ErrPasswordRequired`

#### Scenario: User password, correct one given

- **WHEN** a PDF has a user password and the caller gives it
- **THEN** the result holds the text of each page

#### Scenario: User password, wrong one given

- **WHEN** a PDF has a user password and the caller gives another password
- **THEN** the error matches `ErrWrongPassword`
- **AND** the error text does not hold the password

### Requirement: Resource limits are enforced

The module SHALL enforce a largest document size, a largest page count, a largest size of the extracted text of one
document, and a largest time of one call. Each limit SHALL have a default and an option. The time limit SHALL apply when
the context of the call has no earlier deadline. When a document exceeds a limit, the module SHALL return an error that
matches
`ErrLimitExceeded`.

#### Scenario: Document is larger than the size limit

- **WHEN** the input size is larger than the size limit
- **THEN** the error matches `ErrLimitExceeded` and the engine does not open the document

#### Scenario: Document has more pages than the page limit

- **WHEN** a PDF has more pages than the page limit
- **THEN** the error matches `ErrLimitExceeded`

#### Scenario: Extracted text is larger than the text limit

- **WHEN** the pages of a PDF give more text than the text limit
- **THEN** the error matches `ErrLimitExceeded`

#### Scenario: Time limit with a context that has no deadline

- **WHEN** the caller passes a context with no deadline, sets the time limit to the smallest value, and the page has
  many operators
- **THEN** the error matches `ErrLimitExceeded`

#### Scenario: Content inflates far past its stored size

- **WHEN** a small PDF has content that inflates to 512 MiB
- **THEN** the call returns an error that matches `ErrLimitExceeded`, or a page with the status "unreadable"
- **AND** the process uses less than 1 GiB for the call

#### Scenario: Extractor is used after a limit error

- **WHEN** a document fails with `ErrLimitExceeded` and the caller then extracts a good PDF with the same extractor
- **THEN** the result holds the text of the good PDF

### Requirement: A context stops an extraction

The module SHALL stop an extraction when its context ends, and SHALL return the context error. The extractor SHALL stay
usable.

#### Scenario: Context is already done

- **WHEN** the context of the call is done before the call
- **THEN** the call returns the context error and the engine does not open the document

#### Scenario: Extractor is used after a context error

- **WHEN** a call ended with a context error and the caller then extracts a good PDF with the same extractor
- **THEN** the result holds the text of the good PDF

### Requirement: Document text stays out of errors and logs

The module SHALL NOT write a log. An error of the module SHALL NOT hold text or bytes of the document.

#### Scenario: Error for a damaged document

- **WHEN** a document that holds text fails to open
- **THEN** the error text holds no text of the document

### Requirement: The module is independent of the root module

The module SHALL NOT import a package of the root module. It SHALL build with cgo off. The engine SHALL NOT have access
to the file system, the network or the standard streams of the process.

#### Scenario: Build without cgo and without the workspace

- **WHEN** the module is built with `CGO_ENABLED=0` and `GOWORK=off`
- **THEN** the build passes
- **AND** the module graph does not hold the root module

### Requirement: An extractor is safe for concurrent use

An extractor SHALL accept calls from more than one goroutine. It SHALL return an error for a call after it is closed.

#### Scenario: Calls from two goroutines

- **WHEN** two goroutines extract two PDFs with one extractor
- **THEN** each call returns the text of its own PDF

#### Scenario: Call after close

- **WHEN** a caller closes the extractor and then extracts a PDF
- **THEN** the call returns an error that matches `ErrClosed`
