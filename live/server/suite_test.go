// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"crypto/sha256"
	"fmt"
	"testing"

	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDbnLiveServer(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "dbn-go live server suite")
}

// generateCramReply answers a challenge as a client does, for the tests that
// write to a connection themselves.
func generateCramReply(apiKey string, challenge string) string {
	bucketID := apiKey[dbn_live.API_KEY_LENGTH-dbn_live.BUCKET_ID_LENGTH:]
	return fmt.Sprintf("%x-%s", sha256.Sum256([]byte(challenge+"|"+apiKey)), bucketID)
}

// numberedSymbols returns n distinct symbols.
func numberedSymbols(n int) []string {
	symbols := make([]string, n)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("S%04d", i)
	}
	return symbols
}
