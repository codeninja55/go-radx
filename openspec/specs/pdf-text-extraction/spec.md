# pdf-text-extraction Specification

## Purpose
Lets a caller extract the text of a PDF document page by page, with limits on the resources that the document can use,
and with a report of the pages and characters that have no reliable text.

## Requirements

### Requirement: Text is returned for each page

The module SHALL return one result for each page of a PDF, in page order. Each result SHALL hold the page number, the
text of the page, and a page status. Lines SHALL be separated by LF. The result of a document SHALL hold the name and
version of the engine, and SHALL tell if the document is damaged: the engine reported damage in its structure, or its
last 1,024 bytes do not hold a line that starts with the `startxref` keyword, then a number and the `%%EOF` marker,
with white space between them.

#### Scenario: Engine reports damage of the document

- **WHEN** an entry of the cross-reference table of a PDF is wrong and the engine reports that it rebuilt the table
- **THEN** the result holds the text of each page
- **AND** the result of the document is marked as damaged

#### Scenario: End marker is missing

- **WHEN** a PDF is cut before its `%%EOF` marker and the engine reads it with no report
- **THEN** the result holds the text of each page
- **AND** the result of the document is marked as damaged

#### Scenario: Marker text is not the end of a PDF

- **WHEN** the last 1,024 bytes of a PDF hold the text `%%EOF` only inside a comment
- **THEN** the result of the document is marked as damaged

#### Scenario: Keyword is not at the start of a line

- **WHEN** the `startxref` keyword before the marker is part of a longer word or of a comment
- **THEN** the result of the document is marked as damaged

#### Scenario: Context ended before the read of the end marker

- **WHEN** the context of the call ended before the engine returned its result
- **THEN** the module does not read the end of the document
- **AND** the call returns the error of the context and no document

#### Scenario: Marker has no startxref line before it

- **WHEN** a PDF ends with the `%%EOF` marker and has no `startxref` keyword and number before the marker
- **THEN** the result of the document is marked as damaged

#### Scenario: Trailer is on one line

- **WHEN** a PDF ends with `startxref`, a number and `%%EOF` on one line, with a space between them
- **THEN** the result of the document is not marked as damaged

#### Scenario: Context ends during the read of the end marker

- **WHEN** the context of the call ends while the module reads the end of the document
- **THEN** the call returns the error of the context and no document

#### Scenario: Reader holds fewer bytes than the given size

- **WHEN** the size that the caller gives is larger than the number of bytes that the reader holds
- **THEN** the result of the document is marked as damaged

#### Scenario: Bytes follow the end marker

- **WHEN** a PDF has one NULL byte, a line end, a DOS end-of-file byte, or up to 1,019 other bytes after its `%%EOF`
  marker
- **THEN** the result of the document is not marked as damaged

#### Scenario: Engine is named

- **WHEN** an extraction succeeds
- **THEN** the result holds a non-empty engine name and version

#### Scenario: One page cannot be read

- **WHEN** a PDF opens and the engine reports a warning and no text for its second page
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

The module SHALL report the status "no text" for a page for which the engine returns no text and no warning, for
example a page that is one scanned image. It SHALL NOT run character recognition.

#### Scenario: Page holds only a drawing

- **WHEN** a page holds a filled shape and no text
- **THEN** the page text is empty and the status is "no text"

### Requirement: A problem that the engine reports is shown on the page

The module SHALL NOT guess a character. A page that has text and a warning of the engine SHALL have the status
"partial". The module SHALL remove control characters other than LF and TAB from the page text. The page result SHALL
hold the count of removed characters plus the U+FFFD characters that the engine returned, and a count above zero SHALL
give the status "partial".

#### Scenario: Page has many problems

- **WHEN** a page has text and more than 255 content parts that the engine cannot decode
- **THEN** the page text holds the text and the page has the status "partial"

#### Scenario: Page has many images

- **WHEN** a page has text and more than 10,000 images
- **THEN** the page text holds the text and the page has the status "partial"

#### Scenario: Engine returns a control character

- **WHEN** the engine returns text that holds the character U+0003
- **THEN** the page text does not hold it
- **AND** the page reports a count of 1 and the status "partial"

#### Scenario: Engine returns U+FFFD

- **WHEN** the Unicode map of a font maps a character to U+FFFD
- **THEN** the page text holds U+FFFD
- **AND** the page reports a count of 1 and the status "partial"

#### Scenario: Engine reports a warning for a page with text

- **WHEN** a page has one content part that the engine reads and one that it cannot decode
- **THEN** the page text holds the text of the first part
- **AND** the page has the status "partial"

#### Scenario: Engine reports no problem

- **WHEN** the engine reports no warning for a page and the text holds no removed character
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
`ErrWrongPassword` when the given password does not open it. The password SHALL NOT appear in an error.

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

The module SHALL limit the document size, the page count, the extracted text size, the decoded size of one stream, and
the time of one call. Each limit SHALL have a default and an option. A document that exceeds a limit SHALL give an
error that matches `ErrLimitExceeded`. A limit of the engine that cuts the content of a page SHALL give the same
error. The time limit SHALL apply when the context has no earlier deadline.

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

- **WHEN** the caller passes a context with no deadline and sets the time limit to the smallest value
- **THEN** the error matches `ErrLimitExceeded`

#### Scenario: Content inflates far past its stored size

- **WHEN** a small PDF has content that inflates past the stream limit
- **THEN** the call returns an error that matches `ErrLimitExceeded`

#### Scenario: Page list is larger than the limit of the engine

- **WHEN** the page list of a PDF has 50,000 entries
- **THEN** the error matches `ErrLimitExceeded`

#### Scenario: Extractor is used after a limit error

- **WHEN** a document fails with `ErrLimitExceeded` and the caller then extracts a good PDF with the same extractor
- **THEN** the result holds the text of the good PDF

### Requirement: A context stops an extraction

The module SHALL stop an extraction when its context ends, and SHALL return the context error. It SHALL NOT return a
document when the context ended before the result. The extractor SHALL stay usable.

#### Scenario: Context is already done

- **WHEN** the context of the call is done before the call
- **THEN** the call returns the context error and the engine does not open the document

#### Scenario: Extractor is used after a context error

- **WHEN** a call ended with a context error and the caller then extracts a good PDF with the same extractor
- **THEN** the result holds the text of the good PDF

### Requirement: Document text stays out of errors and logs

The module SHALL NOT write a log. An error of the module SHALL NOT hold text or bytes of the document, in its text or
in its chain. The module SHALL return a read error of the reader of the caller as it is.

#### Scenario: Reader of the caller fails

- **WHEN** the reader of the caller returns an error
- **THEN** the call returns that error and not `ErrNotPDF`

#### Scenario: Error for a damaged document

- **WHEN** a document that holds text fails to open
- **THEN** the error text holds no text of the document
- **AND** the error wraps no error of the engine

### Requirement: The module is independent of the root module

The module SHALL NOT import a package of the root module. It SHALL build with cgo off. The packages that the library
package imports SHALL NOT include a network package or a package that starts a process. The maintainer command for
the corpus comparison is not part of the library package.

#### Scenario: Build without cgo and without the workspace

- **WHEN** the module is built with `CGO_ENABLED=0` and `GOWORK=off`
- **THEN** the build passes
- **AND** the module graph does not hold the root module
- **AND** the package list of the library package holds no `net` package and no `os/exec`

### Requirement: An extractor is safe for concurrent use

An extractor SHALL accept calls from more than one goroutine. It SHALL return an error for a call after it is closed.

#### Scenario: Calls from two goroutines

- **WHEN** two goroutines extract two PDFs with one extractor
- **THEN** each call returns the text of its own PDF

#### Scenario: Call after close

- **WHEN** a caller closes the extractor and then extracts a PDF
- **THEN** the call returns an error that matches `ErrClosed`
