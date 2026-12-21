// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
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

// contextAfterWait tells when autoReconnect is done waiting out its delay: it reads Err right after,
// and its next step is to take socketLock.
type contextAfterWait struct {
	context.Context
	waited func()
}

func (ctx contextAfterWait) Err() error {
	ctx.waited()
	return ctx.Context.Err()
}

// An automatic reconnect that is waiting for another dial to end must not dial after Disconnect, or a device
// that was logged out or dropped by the caller connects again.
func TestDisconnectEndsWaitingAutoReconnect(t *testing.T) {
	for name, afterDisconnect := range map[string]func(*Client){
		"disconnect":                   func(*Client) {},
		"disconnect and connect again": (*Client).resetExpectedDisconnect,
	} {
		t.Run(name, func(t *testing.T) {
			var dials int
			cli := NewClient(&store.Device{ID: &types.JID{User: "6289605618749", Server: types.DefaultUserServer}}, nil)
			cli.SetWebsocketHTTPClient(&http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
				dials++
				cli.expectDisconnect() // ends the retries of a client that got here
				return nil, errors.New("no network in this test")
			})})

			waited, ended := make(chan struct{}), make(chan struct{})
			ctx := contextAfterWait{context.Background(), sync.OnceFunc(func() { close(waited) })}
			cli.socketLock.Lock() // another dial
			go func() {
				cli.autoReconnect(ctx)
				close(ended)
			}()
			<-waited
			cli.expectDisconnect()
			afterDisconnect(cli)
			cli.socketLock.Unlock()
			<-ended

			if dials != 0 {
				t.Error("the client dialed after Disconnect")
			}
		})
	}
}
