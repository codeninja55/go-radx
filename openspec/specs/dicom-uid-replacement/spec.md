# dicom-uid-replacement Specification

## Purpose
Lets a caller replace UIDs in a DICOM data set and obtain the previous values, so that the caller can record the
modification in the Original Attributes Sequence.

## Requirements

### Requirement: Study Instance UID replacement changes the top level only

The library SHALL provide a Study Instance UID replacement that sets the top-level Study Instance UID `(0020,000D)` of a
data set to a replacement UID. The operation SHALL NOT change any other element, at any nesting level.

#### Scenario: Top-level value is replaced

- **WHEN** a data set has the top-level Study Instance UID `S` and the caller replaces it with the valid UID `H`
- **THEN** the top-level Study Instance UID is `H`

#### Scenario: Nested study reference with the same value is kept

- **WHEN** a data set has the top-level Study Instance UID `S`, a Referenced Study Sequence item that also holds `S`,
  and the caller replaces the Study Instance UID with `H`
- **THEN** the top-level Study Instance UID is `H`
- **AND** the item of the Referenced Study Sequence still holds `S`

#### Scenario: Series and SOP Instance UIDs are kept

- **WHEN** the caller replaces the Study Instance UID of a data set
- **THEN** the Series Instance UID and the SOP Instance UID have the values they had before the operation

#### Scenario: An existing Original Attributes Sequence is kept

- **WHEN** a data set already holds an Original Attributes Sequence `(0400,0561)` and the caller replaces the Study
  Instance UID
- **THEN** the Original Attributes Sequence has the items it had before the operation

### Requirement: Study Instance UID replacement returns the previous value

The operation SHALL return a record that holds the Study Instance UID with its previous value. The caller SHALL be able
to pass the record, unchanged, as the previous values of an Original Attributes Sequence item.

#### Scenario: Record holds the previous value

- **WHEN** a data set has the top-level Study Instance UID `S` and the caller replaces it with `H`
- **THEN** the returned record holds exactly one attribute, the Study Instance UID, with the value `S`

#### Scenario: Record keeps the stored value as received

- **WHEN** the stored Study Instance UID is `S` followed by one SPACE and the caller replaces it with `H`
- **THEN** the returned record holds the stored value with its trailing SPACE

#### Scenario: Current value is readable but not a conformant UID

- **WHEN** the stored Study Instance UID is text that is not a conformant UID (for example, a component with a leading
  zero) and the caller replaces it with the valid UID `H`
- **THEN** the top-level Study Instance UID is `H`, the returned record holds the stored text unchanged, and no error is
  returned

#### Scenario: Record is accepted as an Original Attributes item

- **WHEN** the caller appends an Original Attributes Sequence item whose previous values are the returned record
- **THEN** the data set holds an Original Attributes Sequence item whose Modified Attributes Sequence holds the Study
  Instance UID `S`

### Requirement: Replacement with the current value changes nothing

When the replacement UID equals the current Study Instance UID, the operation SHALL leave the data set unchanged, SHALL
return an empty record, and SHALL NOT return an error. Trailing padding of the stored value SHALL be ignored in the
comparison.

#### Scenario: Same value

- **WHEN** a data set has the top-level Study Instance UID `S` and the caller replaces it with `S`
- **THEN** the data set is unchanged, the returned record holds no attribute, and no error is returned

#### Scenario: Stored value is padded with a space

- **WHEN** the stored Study Instance UID is `S` followed by one SPACE and the caller replaces it with `S`
- **THEN** the data set is unchanged and the returned record holds no attribute

#### Scenario: Stored value has more than one NUL pad byte

- **WHEN** the stored Study Instance UID is `S` followed by three NUL bytes and the caller replaces it with `S`
- **THEN** the data set is unchanged and the returned record holds no attribute

### Requirement: Study Instance UID replacement fails without a change

The operation SHALL return a typed error and SHALL leave the data set unchanged when it cannot replace exactly one
readable Study Instance UID with a valid UID. The operation SHALL NOT create a Study Instance UID in a data set that has
none.

#### Scenario: Study Instance UID is absent

- **WHEN** the data set has no top-level Study Instance UID
- **THEN** the operation returns an error that names the Study Instance UID tag, and the data set still has no Study
  Instance UID

#### Scenario: Study Instance UID is empty

- **WHEN** the top-level Study Instance UID is present with no value
- **THEN** the operation returns an error and the data set is unchanged

#### Scenario: Study Instance UID holds only padding

- **WHEN** the top-level Study Instance UID holds only NUL bytes or only SPACE characters
- **THEN** the operation returns an error and the data set is unchanged

#### Scenario: Study Instance UID set in memory holds a value delimiter

- **WHEN** the top-level Study Instance UID was set in memory as one string that holds a backslash
- **THEN** the operation returns an error and the data set is unchanged

#### Scenario: Study Instance UID has VR UN

- **WHEN** the top-level Study Instance UID was read with VR UN and is held as bytes
- **THEN** the operation returns an error and the data set is unchanged

#### Scenario: Study Instance UID holds more than one value

- **WHEN** the top-level Study Instance UID holds two values
- **THEN** the operation returns an error and the data set is unchanged

#### Scenario: Study Instance UID value cannot be loaded

- **WHEN** the top-level Study Instance UID is a deferred value that the library cannot load
- **THEN** the operation returns an error and the data set is unchanged

#### Scenario: Replacement is not a valid UID

- **WHEN** the caller supplies a replacement that is not a conformant UID
- **THEN** the operation returns an error and the data set is unchanged

### Requirement: Errors of a UID replacement hold no UID value

An error that a Study Instance UID replacement returns SHALL NOT contain the current UID value or the replacement UID
value, because a UID can identify a patient study.

#### Scenario: Error text omits the UIDs

- **WHEN** the operation fails for a data set with Study Instance UID `S` and a replacement `H`
- **THEN** the error text contains neither `S` nor `H`

### Requirement: A replaced compressed instance is stored with its pixel data unchanged

A compressed Part 10 file whose Study Instance UID was replaced, and whose previous value was recorded in the Original
Attributes Sequence, SHALL be accepted by a STOW-RS store in its own transfer syntax. The encapsulated Pixel Data
fragments of the stored instance SHALL be byte-identical to those of the file that was read.

#### Scenario: Replace, record and store against the in-repository store

- **WHEN** a caller reads a compressed Part 10 file that holds a nested study reference, replaces its Study Instance
  UID, appends the Original Attributes Sequence item, and sends the file to the in-repository STOW-RS server
- **THEN** the server accepts the instance under the replacement Study Instance UID
- **AND** the stored instance has the transfer syntax of the file that was read
- **AND** the encapsulated Pixel Data fragments are byte-identical to those of the file that was read
- **AND** the Series Instance UID and the SOP Instance UID are those of the file that was read
- **AND** each nested study reference of the stored instance holds the value it held in the file that was read
- **AND** the Original Attributes Sequence holds the previous Study Instance UID

### Requirement: UID remapping ignores trailing padding of a stored value

A UID remapping SHALL ignore trailing NULL and SPACE padding of a stored UI value when it looks the value up in the
map of the caller. The rule SHALL apply at every nesting level.

#### Scenario: Stored value has more than one NULL pad byte

- **WHEN** a UI value is stored as the UID `S` and more than one trailing NULL byte, at the top level or in a sequence
  item, and the caller remaps `S` to `H`
- **THEN** the value is `H`, and the returned record holds the previous value
