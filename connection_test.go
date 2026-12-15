// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"go.mau.fi/whatsmeow/store"
)

// A login recorded after the socket closed must not make a read that saw it open report a login.
func TestConnectionStateIgnoresLoginRecordedAfterClose(t *testing.T) {
	conn := &connection{}
	conn.isOpen = func() bool {
		// Between this answer and whatever is read next, the socket closes and its login is recorded.
		conn.loggedIn.Store(true)
		return true
	}
	cli := &Client{}
	cli.connection.Store(conn)

	if connected, loggedIn := cli.ConnectionState(); !connected || loggedIn {
		t.Fatalf("ConnectionState() = %t, %t; want true, false", connected, loggedIn)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (rt roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

// A stream error handler reconnects with the context of the connection that got the error, which
// must not stay reachable from the new one.
func TestReconnectInHandlerReleasesOldConnection(t *testing.T) {
	type callerKey struct{}
	opened := context.WithValue(context.Background(), callerKey{}, "caller")
	old := &connection{ctx: opened}

	var dialed context.Context
	cli := NewClient(&store.Device{}, nil)
	cli.SetPreLoginHTTPClient(&http.Client{Transport: roundTripper(func(req *http.Request) (*http.Response, error) {
		dialed = req.Context()
		return nil, errors.New("no network in this test")
	})})
	_ = cli.connect(context.WithValue(opened, connectionKey{}, old))

	if dialed == nil {
		t.Fatal("the client never dialed")
	} else if dialed.Value(connectionKey{}) != nil {
		t.Error("the new dial still refers to the old connection")
	} else if dialed.Value(callerKey{}) != "caller" {
		t.Error("the new dial lost the context the old connection was opened with")
	}
}
