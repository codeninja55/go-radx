package command

import (
	"fmt"
	"net"
	"slices"
	"strconv"

	"github.com/codeninja55/go-radx/cmd/radx/internal/exitcode"
	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
)

func parseCompressedSyntaxes(values []string) ([]dicom.TransferSyntax, error) {
	var syntaxes []dicom.TransferSyntax
	for _, value := range values {
		ts, ok := resolveTransferSyntax(value)
		if !ok || !ts.IsRecognised() || !ts.IsEncapsulated() {
			return nil, &exitcode.UsageErr{Message: fmt.Sprintf(
				"--transfer-syntax %q must be a recognised encapsulated transfer syntax UID or keyword", value)}
		}
		if !slices.Contains(syntaxes, ts) {
			syntaxes = append(syntaxes, ts)
		}
	}
	return syntaxes, nil
}

// parseAETitles validates a calling/called AE-title pair before any dial. An over-long or
// otherwise malformed title is a usage-class fault (exit 2), the same class echo raises, so the
// fault is reported as an invocation error rather than a network failure.
func parseAETitles(calling, called string) (callingAE, calledAE dimse.AETitle, err error) {
	callingAE, parseErr := dimse.ParseAETitle(calling)
	if parseErr != nil {
		return "", "", &exitcode.UsageErr{Message: fmt.Sprintf("invalid --calling-ae: %v", parseErr)}
	}
	calledAE, parseErr = dimse.ParseAETitle(called)
	if parseErr != nil {
		return "", "", &exitcode.UsageErr{Message: fmt.Sprintf("invalid --called-ae: %v", parseErr)}
	}
	return callingAE, calledAE, nil
}

// hostPort joins a host and port into the address dimse.Associate dials. It is the single place
// the CLI builds a DICOM peer address, so every network command formats it identically.
func hostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}
