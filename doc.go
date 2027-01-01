// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Package zh3 implements HTTP/3 and single-session WebTransport over
// zqic. A urex runtime owns the UDP socket, transport and HTTP drivers.
//
// Mount [Binding.Middleware] before creating the runtime. After [Binding.BindFD],
// admit a prepared opening with [Binding.Accept] or [Binding.Dial]. A server
// arms one accept for each connection it is ready to handle. Operations
// and callbacks on a binding are serialized on that runtime's owner.
//
// A refused request or send retains no input or callback. If [Conn.Request]
// returns iox.ErrWouldBlock, use [Conn.WaitRequest] to check for capacity and
// register a wake. A wake reserves no stream. If [Exchange.Send] is busy,
// retry from the pending command's [Result] after it succeeds.
//
// Once [Exchange.Send] or [Exchange.SendWhen] returns nil, the binding owns
// retries. SendWhen checks permission before the first write and each retry.
// Keep the input unchanged through the result callback or, without one,
// until the connection closes.
// The result counts body bytes accepted locally, even on error. Peer receipt
// and application acknowledgment are separate observations.
//
// The binding preallocates stream slots and field storage during preparation.
// QUIC allocates its own stream state and writer buffers on first use.
// Received fields, body spans and datagram payloads are borrowed only for
// their callbacks. Copy data before retaining it or lending it to a send.
package zh3
