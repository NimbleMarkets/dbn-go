// Copyright (c) 2026 Neomantra Corp

// Package dbn_live_server serves DBN to clients over Databento's Live (LSG)
// protocol, so a Live client can be run and tested without Databento's
// gateway. It is not affiliated with Databento, and nothing it does is billed.
//
// There are two servers:
//
//   - Server replays DBN files, at the pace they were recorded or any other.
//   - StreamServer sends on records as it is given them, from a program or
//     from a DBN stream.
//
// Each is made from its config, ServerConfig or StreamConfig, and is then
// given a listener:
//
//	server, err := dbn_live_server.NewServer(dbn_live_server.ServerConfig{
//	    Files: []string{"trades.dbn.zst"},
//	    Rate:  1,
//	})
//	listener, err := net.Listen("tcp", "127.0.0.1:13000")
//	err = server.Serve(listener) // returns after server.Close
//
// The client, and the messages that both sides exchange, are in package
// dbn_live. The command dbn-go-live-server runs either server.
package dbn_live_server
