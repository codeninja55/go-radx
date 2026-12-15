# Spec Delta

## Purpose

Lets a caller obtain the document of a DICOM Encapsulated Document instance, and tells the caller if the returned bytes
are exactly the original document.

## ADDED Requirements

### Requirement: The encapsulated document is returned with its length state

The library SHALL provide an accessor on a data set that returns the bytes of Encapsulated Document `(0042,0011)`, the
value of MIME Type of Encapsulated Document `(0042,0012)`, and a length state. The length state SHALL be one of
"matches", "absent" and "disagrees".

#### Scenario: Length element equals the value length less one

- **WHEN** the value of Encapsulated Document has 12 bytes and Encapsulated Document Length is 11
- **THEN** the accessor returns the first 11 bytes
- **AND** the length state is "matches"

#### Scenario: Length element equals the value length

- **WHEN** the value of Encapsulated Document has 12 bytes and Encapsulated Document Length is 12
- **THEN** the accessor returns the 12 bytes
- **AND** the length state is "matches"

#### Scenario: Length element is absent

- **WHEN** the data set has no Encapsulated Document Length
- **THEN** the accessor returns the value as stored, with a pad byte if the writer added one
- **AND** the length state is "absent"

#### Scenario: MIME type is absent

- **WHEN** the data set has no MIME Type of Encapsulated Document
- **THEN** the accessor returns the document and an empty MIME type

### Requirement: A length that disagrees is reported and not repaired

The accessor SHALL return the value as stored and the length state "disagrees" when Encapsulated Document Length is
present and is not equal to the value length or to the value length less one. It SHALL NOT trim or extend the value.

#### Scenario: Length element is larger than the value length

- **WHEN** the value of Encapsulated Document has 12 bytes and Encapsulated Document Length is 40
- **THEN** the accessor returns the 12 bytes
- **AND** the length state is "disagrees"

#### Scenario: Length element is much smaller than the value length

- **WHEN** the value of Encapsulated Document has 12 bytes and Encapsulated Document Length is 4
- **THEN** the accessor returns the 12 bytes
- **AND** the length state is "disagrees"

#### Scenario: Length element holds no integer

- **WHEN** Encapsulated Document Length is present and its value cannot be read as one integer
- **THEN** the accessor returns the value as stored
- **AND** the length state is "disagrees"

### Requirement: A missing or unloadable document is a typed error

The accessor SHALL return a `*ValueError` when Encapsulated Document is absent or its value cannot be loaded. The error
text SHALL NOT hold bytes of the document.

#### Scenario: Encapsulated Document is absent

- **WHEN** the data set has no Encapsulated Document
- **THEN** the accessor returns a `*ValueError` for tag `(0042,0011)`

#### Scenario: Value cannot be loaded

- **WHEN** the value of Encapsulated Document is a deferred value and its load fails
- **THEN** the accessor returns a `*ValueError` that wraps the cause

### Requirement: The accessor does not change the data set

The accessor SHALL NOT change an element of the data set. A data set that is written after the call SHALL be the same as
one that is written before the call.

#### Scenario: Data set is written after the call

- **WHEN** a caller reads a file, calls the accessor, and writes the data set
- **THEN** the written bytes equal the bytes written without the call
