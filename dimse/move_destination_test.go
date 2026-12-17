package dimse

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/acse"
	"github.com/codeninja55/go-radx/dimse/dul"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

type moveDestinationProbe struct {
	t         *testing.T
	wantStore *dicom.DataSet
	stores    int
	releases  int
}

func (a *moveDestinationProbe) Store(_ context.Context, ds *dicom.DataSet, _ ...StoreOption) (Status, error) {
	a.t.Helper()
	if a.wantStore == nil || ds != a.wantStore {
		a.t.Fatal("unexpected Store on destination association")
	}
	a.stores++
	return StatusStoreSuccess, nil
}

func (a *moveDestinationProbe) nextMessageID() uint16 {
	a.t.Helper()
	if a.wantStore == nil {
		a.t.Fatal("unexpected nextMessageID on destination association")
	}
	return 1
}

func (a *moveDestinationProbe) closeTransport() {
	a.t.Helper()
	a.t.Fatal("unexpected closeTransport on destination association")
}

func (a *moveDestinationProbe) Release(ctx context.Context) error {
	a.releases++
	return ctx.Err()
}

// stalledReleaseProbe models a destination that withholds the A-RELEASE-RP.
type stalledReleaseProbe struct {
	moveStorageAssociation
	started chan struct{}
	stop    chan struct{}
	closed  bool
}

func (a *stalledReleaseProbe) Release(ctx context.Context) error {
	a.stop = make(chan struct{})
	close(a.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-a.stop:
		return errors.New("release stalled")
	}
}

func (a *stalledReleaseProbe) unblock()        { close(a.stop) }
func (a *stalledReleaseProbe) closeTransport() { a.closed = true }

func TestMoveDestinationAssociation(t *testing.T) {
	firstPair := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.2", TransferSyntax: dicom.JPEG2000Lossless}
	secondPair := StorageSyntax{SOPClass: firstPair.SOPClass, TransferSyntax: dicom.JPEGLSLossless}
	bothPairs := []StorageSyntax{firstPair, secondPair}
	for _, tt := range []struct {
		name       string
		hasCurrent bool
		pairs      []StorageSyntax
		pair       StorageSyntax
		exact      bool
		wantOpen   []StorageSyntax
		reject     bool
	}{
		{name: "native uses initial", hasCurrent: true},
		{name: "first pair reopens", hasCurrent: true, pair: firstPair, exact: true, wantOpen: bothPairs[:1]},
		{name: "known pair reuses", hasCurrent: true, pairs: bothPairs[:1], pair: firstPair, exact: true},
		{
			name: "second pair fails to reopen", hasCurrent: true, pairs: bothPairs[:1],
			pair: secondPair, exact: true, wantOpen: bothPairs, reject: true,
		},
		{name: "native instance after a failed reopen", pairs: bothPairs[:1], wantOpen: bothPairs[:1]},
		{name: "second pair reuses", hasCurrent: true, pairs: bothPairs, pair: secondPair, exact: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := &moveDestinationProbe{t: t}
			next := &moveDestinationProbe{t: t}
			var opens int
			destination := moveDestination{
				pairs: append([]StorageSyntax(nil), tt.pairs...),
				// Each row models a retrieve after its first destination association opened.
				opened: true,
				open: func(_ context.Context, contexts []PresentationContext) (moveStorageAssociation, error) {
					opens++
					if tt.wantOpen == nil {
						t.Fatal("unexpected destination open")
					}
					want, err := AddDedicatedContexts(StorageContexts(), tt.wantOpen...)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(contexts, want) {
						t.Error("open did not propose the preset and all known pairs")
					}
					if tt.reject {
						return nil, &AssociationError{Kind: AssociationRejected}
					}
					return next, nil
				},
			}
			if tt.hasCurrent {
				destination.assoc = current
			}

			got, err := destination.association(t.Context(), tt.pair, tt.exact)
			var want moveStorageAssociation = current
			wantOpens, wantReleases := 0, 0
			if tt.wantOpen != nil {
				want, wantOpens = next, 1
				if tt.hasCurrent {
					wantReleases = 1
				}
			}
			if tt.reject {
				want = nil
				rejection, ok := errors.AsType[*AssociationError](err)
				if !ok || rejection.Kind != AssociationRejected {
					t.Fatalf("reopen error = %v, want AssociationRejected", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got != want || destination.assoc != want || opens != wantOpens {
				t.Fatalf("association = %p, current = %p, opens = %d, want %p, %p, %d",
					got, destination.assoc, opens, want, want, wantOpens)
			}
			// A pair joins the known pairs only when its association opens, so that a refused
			// proposal does not fail the later instances the destination accepted before.
			wantPairs := tt.pairs
			if tt.wantOpen != nil && !tt.reject {
				wantPairs = tt.wantOpen
			}
			if !slices.Equal(destination.pairs, wantPairs) {
				t.Errorf("known pairs = %v, want %v", destination.pairs, wantPairs)
			}
			if current.releases != wantReleases || next.releases != 0 {
				t.Fatalf("releases = %d/%d, want %d/0", current.releases, next.releases, wantReleases)
			}
		})
	}
	t.Run("cancel interrupts the replacement release", func(t *testing.T) {
		current := &stalledReleaseProbe{started: make(chan struct{})}
		destination := moveDestination{
			assoc: current,
			open: func(context.Context, []PresentationContext) (moveStorageAssociation, error) {
				t.Error("unexpected destination open after cancel")
				return nil, context.Canceled
			},
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := destination.association(ctx, firstPair, true)
			done <- err
		}()
		<-current.started
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("association error = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			current.unblock()
			t.Fatal("cancel did not interrupt the replacement release")
		}
		if !current.closed || destination.assoc != nil {
			t.Fatalf("closed = %t, current = %v, want a closed transport and no association",
				current.closed, destination.assoc)
		}
	})
	t.Run("release is idempotent", func(t *testing.T) {
		current := &moveDestinationProbe{t: t}
		destination := moveDestination{assoc: current}
		destination.release(context.Background())
		destination.release(context.Background())
		if current.releases != 1 || destination.assoc != nil {
			t.Fatalf("releases = %d, current = %v, want one release and no association", current.releases, destination.assoc)
		}
	})
}

func TestMoveDestinationAssociationContextLimit(t *testing.T) {
	file := readStoreFixture(t, "liver_j2k.dcm")
	sop, ok := file.DataSet.GetString(tagSOPClassUID)
	if !ok {
		t.Fatal("fixture has no SOP Class UID")
	}
	known := StorageSyntax{SOPClass: dicom.SOPClassUID(sop), TransferSyntax: dicom.JPEG2000Lossless}
	pairs := []StorageSyntax{known}
	for i := range 128 - len(StorageContexts()) - 1 {
		pairs = append(pairs, StorageSyntax{
			SOPClass: dicom.SOPClassUID(fmt.Sprintf("1.2.3.%d", i)), TransferSyntax: dicom.JPEG2000Lossless,
		})
	}
	initial := &moveDestinationProbe{t: t}
	destination := moveDestination{
		assoc: initial,
		pairs: pairs,
		open: func(context.Context, []PresentationContext) (moveStorageAssociation, error) {
			t.Fatal("a pair over the context limit must not open an association")
			return nil, nil
		},
	}
	file.DataSet.SetString(tagSOPClassUID, "1.2.3.128")
	_, err := destination.store(t.Context(), file, "SCU", 1)
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("over-limit store error = %v, want *ValidationError", err)
	}
	if initial.releases != 0 || destination.assoc != initial || !reflect.DeepEqual(destination.pairs, pairs) {
		t.Fatalf("over-limit pair changed the current association or its pairs: releases = %d", initial.releases)
	}
	file.DataSet.SetString(tagSOPClassUID, sop)
	initial.wantStore = file.DataSet
	status, err := destination.store(t.Context(), file, "SCU", 1)
	if err != nil || !status.IsSuccess() || initial.stores != 1 || initial.releases != 0 || destination.assoc != initial {
		t.Fatalf("known-pair store = (%s, %v), stores = %d, releases = %d, current = %p",
			status, err, initial.stores, initial.releases, destination.assoc)
	}
}

func TestMoveDestinationCancelDuringReopenDial(t *testing.T) {
	file := readStoreFixture(t, "liver_j2k.dcm")
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithDeadline(t.Context(), deadline)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ae, err := NewAE("MOVE", WithTLS(&tls.Config{}))
	if err != nil {
		t.Fatal(err)
	}

	dialReturned := make(chan struct{})
	peerResult := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			peerResult <- err
			return
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(deadline); err != nil {
			peerResult <- err
			return
		}
		// Receiving the first TLS record synchronizes cancellation with AE.dial.
		var recordType [1]byte
		_, err = io.ReadFull(conn, recordType[:])
		cancel()
		<-dialReturned
		peerResult <- err
	}()

	initial := &moveDestinationProbe{t: t}
	var dialErr error
	destination := moveDestination{
		assoc: initial,
		open: func(ctx context.Context, contexts []PresentationContext) (moveStorageAssociation, error) {
			assoc, err := ae.Associate(ctx, ln.Addr().String(), "DEST", contexts)
			dialErr = err
			return assoc, err
		},
	}
	_, err = destination.store(ctx, file, "SCU", 1)
	close(dialReturned)
	if peerErr := <-peerResult; peerErr != nil {
		t.Fatal(peerErr)
	}
	var associationErr *AssociationError
	if !errors.As(dialErr, &associationErr) || associationErr.Kind != AssociationNotEstablished || initial.releases != 1 {
		t.Fatalf("reopen dial error = %v, initial releases = %d", dialErr, initial.releases)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("store error = %v, want context.Canceled so C-CANCEL excludes it from Failed", err)
	}
}

func TestMoveDestinationClosesTransportWhenReleaseTimesOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	clientConn := dul.NewConn(client, time.Second)
	peerConn := dul.NewConn(peer, time.Second)
	contexts := StorageContexts()
	peerResult := make(chan error, 1)
	go func() {
		_, err := acse.Accept(ctx, peerConn, acse.AcceptParams{
			CalledAETitle: "DEST", Supported: toSupportedContexts(contexts),
		})
		if err != nil {
			peerResult <- err
			return
		}
		request, err := peerConn.ReadPDU(ctx)
		if err != nil {
			peerResult <- err
			return
		}
		if _, ok := request.(*pdu.ReleaseRQ); !ok {
			peerResult <- fmt.Errorf("got %T, want A-RELEASE-RQ", request)
			return
		}
		_, err = peerConn.ReadPDU(ctx)
		peerResult <- err
	}()

	requestor, err := acse.Associate(ctx, clientConn, acse.Request{
		CalledAETitle: "DEST", CallingAETitle: "MOVE", MaxPDULength: 16384, Contexts: toPDUContextsRQ(contexts),
	})
	if err != nil {
		t.Fatal(err)
	}
	destination := moveDestination{assoc: &Association{requestor: requestor}, acseTimeout: 50 * time.Millisecond}
	destination.release(context.Background())
	if err := <-peerResult; !errors.Is(err, io.EOF) {
		t.Fatalf("destination transport read after unanswered release = %v, want EOF", err)
	}
}

func TestMoveDestinationDialsUnreachableDestinationOnce(t *testing.T) {
	refused := errors.New("connection refused")
	opens := 0
	destination := moveDestination{
		open: func(context.Context, []PresentationContext) (moveStorageAssociation, error) {
			opens++
			return nil, refused
		},
	}
	for range 3 {
		if _, err := destination.association(t.Context(), StorageSyntax{}, false); !errors.Is(err, refused) {
			t.Fatalf("association error = %v, want the open error", err)
		}
	}
	if opens != 1 {
		t.Errorf("destination dialled %d times, want 1", opens)
	}
}

func TestMoveDestinationDialsAgainAfterRefusedFirstPair(t *testing.T) {
	refused := errors.New("association refused")
	probe := &moveDestinationProbe{t: t}
	opens := 0
	destination := moveDestination{
		open: func(_ context.Context, contexts []PresentationContext) (moveStorageAssociation, error) {
			opens++
			if len(contexts) > len(StorageContexts()) {
				return nil, refused
			}
			return probe, nil
		},
	}
	pair := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.7", TransferSyntax: dicom.JPEG2000Lossless}
	// The refusal can come from the proposal of the pair, so the Storage preset alone gets its own dial.
	assoc, err := destination.association(t.Context(), pair, true)
	if err != nil || assoc != probe {
		t.Fatalf("association for the first pair: error = %v, want the association of the preset", err)
	}
	if assoc, err := destination.association(t.Context(), StorageSyntax{}, false); err != nil || assoc != probe {
		t.Fatalf("association for a native instance: error = %v, want the same association", err)
	}
	if opens != 2 {
		t.Errorf("destination dialled %d times, want 2", opens)
	}
}

func TestMoveDestinationBoundsDialsForCompressedInstances(t *testing.T) {
	refused := errors.New("connection refused")
	opens := 0
	destination := moveDestination{
		open: func(context.Context, []PresentationContext) (moveStorageAssociation, error) {
			opens++
			return nil, refused
		},
	}
	pair := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.7", TransferSyntax: dicom.JPEG2000Lossless}
	for range 4 {
		if _, err := destination.association(t.Context(), pair, true); !errors.Is(err, refused) {
			t.Fatalf("association error = %v, want the open error", err)
		}
	}
	// One dial proposes the pair, and one more proposes the Storage preset alone.
	if opens != 2 {
		t.Errorf("destination dialled %d times, want 2", opens)
	}
}

// refusingDestination opens an association only for a proposal that accept allows. It answers a
// refused proposal with a permanent A-ASSOCIATE-RJ, and it counts the dials.
type refusingDestination struct {
	t      *testing.T
	accept func(contexts []PresentationContext) bool
	result uint8
	dials  int
}

func (r *refusingDestination) open(_ context.Context, contexts []PresentationContext) (moveStorageAssociation, error) {
	r.dials++
	if !r.accept(contexts) {
		return nil, &AssociationError{Kind: AssociationRejected, Result: r.result, Source: 1, Reason: 1}
	}
	return &openProbe{}, nil
}

type openProbe struct{ moveStorageAssociation }

func (*openProbe) Release(context.Context) error { return nil }

func proposes(contexts []PresentationContext, pair StorageSyntax) bool {
	return slices.ContainsFunc(contexts, func(pc PresentationContext) bool {
		return pc.AbstractSyntax == pair.SOPClass && len(pc.TransferSyntaxes) == 1 &&
			pc.TransferSyntaxes[0] == pair.TransferSyntax
	})
}

// A destination that refuses the preset alone, and accepts a proposal with a compressed pair, gets
// that proposal for a later instance.
func TestMoveDestinationProposesANewPairAfterARefusedPreset(t *testing.T) {
	pair := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.2", TransferSyntax: dicom.JPEG2000Lossless}
	dest := &refusingDestination{t: t, result: 1, accept: func(c []PresentationContext) bool { return proposes(c, pair) }}
	d := moveDestination{open: dest.open}
	if _, err := d.association(t.Context(), StorageSyntax{}, false); err == nil {
		t.Fatal("the preset alone opened, want the refusal")
	}
	// A second native instance must not dial the refused proposal again.
	if _, err := d.association(t.Context(), StorageSyntax{}, false); err == nil || dest.dials != 1 {
		t.Fatalf("second native instance: error = %v after %d dials, want the refusal after one dial", err, dest.dials)
	}
	if _, err := d.association(t.Context(), pair, true); err != nil || dest.dials != 2 {
		t.Fatalf("compressed instance: error = %v after %d dials, want an association after two dials", err, dest.dials)
	}
}

// A pair that the destination refused for good is not proposed for each later instance.
func TestMoveDestinationDoesNotProposeARefusedPairAgain(t *testing.T) {
	pair := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.2", TransferSyntax: dicom.JPEG2000Lossless}
	dest := &refusingDestination{t: t, result: 1, accept: func(c []PresentationContext) bool { return !proposes(c, pair) }}
	d := moveDestination{open: dest.open}
	for range 5 {
		// The association with the known pairs carries the instance; Store decides what it sends.
		if _, err := d.association(t.Context(), pair, true); err != nil {
			t.Fatalf("association for an instance of the refused pair: %v", err)
		}
	}
	if dest.dials != 2 {
		t.Errorf("dials = %d, want one with the pair and one with the known pairs", dest.dials)
	}
}

// A transient rejection says nothing about the proposal, so the bound on dials stays.
func TestMoveDestinationBoundsDialsAfterATransientRejection(t *testing.T) {
	pair := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.2", TransferSyntax: dicom.JPEG2000Lossless}
	dest := &refusingDestination{t: t, result: 2, accept: func([]PresentationContext) bool { return false }}
	d := moveDestination{open: dest.open}
	for range 5 {
		if _, err := d.association(t.Context(), pair, true); err == nil {
			t.Fatal("association opened, want the rejection")
		}
	}
	if dest.dials != 2 {
		t.Errorf("dials = %d, want two", dest.dials)
	}
}
