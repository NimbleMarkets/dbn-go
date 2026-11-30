// Copyright (c) 2026 Neomantra Corp

package tui

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
)

const testDownloadKey = "db-testkeytestkeytestkeytestkey00"

// recordingServer serves body at every path and records the requests it gets.
type recordingServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []*http.Request
}

func newRecordingServer(t *testing.T, useTLS bool, handler http.HandlerFunc) *recordingServer {
	t.Helper()
	rs := &recordingServer{}
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		rs.requests = append(rs.requests, r.Clone(r.Context()))
		rs.mu.Unlock()
		handler(w, r)
	})
	if useTLS {
		rs.Server = httptest.NewTLSServer(wrapped)
	} else {
		rs.Server = httptest.NewServer(wrapped)
	}
	t.Cleanup(rs.Close)
	return rs
}

func (rs *recordingServer) received() []*http.Request {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return append([]*http.Request(nil), rs.requests...)
}

func serveBody(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }
}

// testDownloadManager returns a manager that does not retry and trusts test
// TLS certificates. When trusted servers are given, only their URLs are
// allowed to receive the API key; otherwise the production rule applies.
func testDownloadManager(trusted ...*recordingServer) *DownloadManager {
	noRetries := 0
	dm := &DownloadManager{
		databentoApiKey: testDownloadKey,
		progressCh:      make(chan DownloadProgressMsg, 100_000),
		retryMax:        &noRetries,
		httpClient: &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // test servers use self-signed certificates
		}},
	}
	if len(trusted) > 0 {
		dm.urlAllowed = func(u *url.URL) error {
			for _, rs := range trusted {
				if base, _ := url.Parse(rs.URL); u.Scheme == "https" && u.Host == base.Host {
					return nil
				}
			}
			return http.ErrNotSupported
		}
	}
	return dm
}

func sha256Hash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// chdirToSubdir makes root/work the current directory, so a path escaping
// the download directory still lands inside the test's temp dir.
func chdirToSubdir(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	return root
}

// filesUnder lists every file under root, relative to root.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, rel)
		}
		return nil
	})
	return files
}

func download(dm *DownloadManager, desc DownloadDesc) error {
	if desc.JobID == "" {
		desc.JobID = "JOB"
	}
	return dm.performDownload(context.Background(), DownloadItem{Desc: desc, DestFile: filepath.Join(desc.JobID, desc.Filename)})
}

// A symlink already at the job directory's path must not send the download
// outside the download directory.
func TestPerformDownload_DoesNotFollowSymlinkedJobDir(t *testing.T) {
	const body = "dbn file contents"
	server := newRecordingServer(t, true, serveBody(body))
	chdirToSubdir(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, "JOB"); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}

	err := download(testDownloadManager(server), DownloadDesc{
		JobID: "JOB",
		Url:   server.URL + "/v0/batch/download/job/data.dbn.zst", Filename: "data.dbn.zst",
		FileHash: sha256Hash(body), Size: uint64(len(body)),
	})
	if err == nil {
		t.Error("performDownload wrote through a symlinked job directory")
	}
	if files := filesUnder(t, outside); len(files) != 0 {
		t.Errorf("performDownload created %v outside the download directory", files)
	}
}

func TestPerformDownload_WritesVerifiedFile(t *testing.T) {
	const body = "dbn file contents"
	server := newRecordingServer(t, true, serveBody(body))
	root := chdirToSubdir(t)

	err := download(testDownloadManager(server), DownloadDesc{
		JobID: "JOB",
		Url:   server.URL + "/v0/batch/download/job/data.dbn.zst", Filename: "data.dbn.zst",
		FileHash: sha256Hash(body), Size: uint64(len(body)),
	})
	if err != nil {
		t.Fatalf("performDownload: %v", err)
	}
	got, err := os.ReadFile(filepath.Join("JOB", "data.dbn.zst"))
	if err != nil || string(got) != body {
		t.Fatalf("downloaded file = %q, %v; want %q", got, err, body)
	}
	if files := filesUnder(t, root); len(files) != 1 {
		t.Errorf("files left behind: %v, want only work/JOB/data.dbn.zst", files)
	}
	requests := server.received()
	if len(requests) != 1 || !strings.HasPrefix(requests[0].Header.Get("Authorization"), "Basic ") {
		t.Errorf("expected one authorized request, got %d", len(requests))
	}
}

// The API key must only be sent over HTTPS to Databento, whatever URL the
// file listing names.
func TestPerformDownload_NeverSendsKeyToUntrustedURL(t *testing.T) {
	plain := newRecordingServer(t, false, serveBody("x"))
	secure := newRecordingServer(t, true, serveBody("x"))
	chdirToSubdir(t)

	for _, rawURL := range []string{
		plain.URL + "/file",  // not https
		secure.URL + "/file", // https, but not a Databento host
		"http://hist.databento.com/file",
		"https://hist.databento.com.evil.example/file",
		"https://evil.example/hist.databento.com/file",
		"https://databento.com@evil.example/file",
		"https://key:secret@hist.databento.com/file",
		"https://hist.databento.com:8443/file",
		"ftp://hist.databento.com/file",
		"file:///etc/passwd",
		"://bad",
	} {
		err := download(testDownloadManager(), DownloadDesc{Url: rawURL, Filename: "data.dbn.zst"})
		if err == nil {
			t.Errorf("download from %q succeeded, want an error", rawURL)
		}
	}
	if n := len(plain.received()) + len(secure.received()); n != 0 {
		t.Errorf("%d requests reached servers that are not Databento", n)
	}
}

func TestDownloadURLAllowed_AcceptsDatabentoHTTPS(t *testing.T) {
	for _, rawURL := range []string{
		"https://hist.databento.com/v0/batch/download/JOB/file.dbn.zst",
		"https://HIST.Databento.com/v0/batch/download/JOB/file.dbn.zst",
		"https://hist.databento.com:443/file",
		"https://databento.com/file",
	} {
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		if err := databentoDownloadURLAllowed(u); err != nil {
			t.Errorf("databentoDownloadURLAllowed(%q) = %v, want nil", rawURL, err)
		}
	}
}

// A redirect must not carry the API key to a host that may not receive it,
// and must not downgrade to plain HTTP.
func TestPerformDownload_RedirectDoesNotLeakKey(t *testing.T) {
	const body = "redirected contents"
	other := newRecordingServer(t, true, serveBody(body))
	plain := newRecordingServer(t, false, serveBody(body))
	chdirToSubdir(t)

	toOther := newRecordingServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/cdn/file", http.StatusFound)
	})
	if err := download(testDownloadManager(toOther), DownloadDesc{Url: toOther.URL + "/file", Filename: "a.dbn.zst",
		FileHash: sha256Hash(body), Size: uint64(len(body))}); err != nil {
		t.Fatalf("download via https redirect: %v", err)
	}
	requests := other.received()
	if len(requests) != 1 {
		t.Fatalf("redirect target got %d requests, want 1", len(requests))
	}
	if auth := requests[0].Header.Get("Authorization"); auth != "" {
		t.Errorf("API key was forwarded to the redirect target: Authorization %q", auth)
	}

	toPlain := newRecordingServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/file", http.StatusFound)
	})
	if err := download(testDownloadManager(toPlain), DownloadDesc{Url: toPlain.URL + "/file", Filename: "b.dbn.zst",
		FileHash: sha256Hash(body), Size: uint64(len(body))}); err == nil {
		t.Error("download via redirect to plain http succeeded, want an error")
	}
	if n := len(plain.received()); n != 0 {
		t.Errorf("plain-http redirect target got %d requests, want 0", n)
	}
}

// The file name comes from the server; it must name a file in the download
// directory and nothing else.
func TestPerformDownload_RejectsFilenameOutsideDownloadDir(t *testing.T) {
	const body = "x"
	server := newRecordingServer(t, true, serveBody(body))
	root := chdirToSubdir(t)
	abs := filepath.Join(root, "abs.dbn.zst")

	for _, name := range []string{"../escape.dbn.zst", abs, "sub/file.dbn.zst", `sub\file.dbn.zst`, "..", ".", "", "C:file.dbn.zst", "a\x00b", "a\nb",
		"...", ".. ", "file.dbn.zst.", "file.dbn.zst ", " ", "NUL", "con", "Aux.dbn.zst", "COM1.txt", "lpt9", "NUL .txt"} {
		err := download(testDownloadManager(server), DownloadDesc{
			Url: server.URL + "/file", Filename: name, FileHash: sha256Hash(body), Size: 1,
		})
		if err == nil {
			t.Errorf("download to %q succeeded, want an error", name)
		}
	}
	if files := filesUnder(t, root); len(files) != 0 {
		t.Errorf("files were created: %v", files)
	}
	if n := len(server.received()); n != 0 {
		t.Errorf("%d requests were sent for rejected file names, want 0", n)
	}
}

func TestPerformDownload_RejectsWrongContent(t *testing.T) {
	const body = "the real contents"
	for _, tc := range []struct {
		name string
		desc DownloadDesc
	}{
		{"hash_mismatch", DownloadDesc{FileHash: sha256Hash("something else"), Size: uint64(len(body))}},
		{"larger_than_declared", DownloadDesc{FileHash: sha256Hash(body), Size: uint64(len(body)) - 1}},
		{"smaller_than_declared", DownloadDesc{FileHash: sha256Hash(body), Size: uint64(len(body)) + 1}},
		{"unsupported_hash", DownloadDesc{FileHash: "md5:d41d8cd98f00b204e9800998ecf8427e", Size: uint64(len(body))}},
		{"missing_hash", DownloadDesc{Size: uint64(len(body))}},
		{"zero_size_listed", DownloadDesc{FileHash: sha256Hash(body), Size: 0}},
		{"zero_size_and_missing_hash", DownloadDesc{}},
		{"size_beyond_int64", DownloadDesc{FileHash: sha256Hash(body), Size: 1 << 63}},
		{"size_max_uint64", DownloadDesc{FileHash: sha256Hash(body), Size: 1<<64 - 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newRecordingServer(t, true, serveBody(body))
			root := chdirToSubdir(t)
			tc.desc.Url, tc.desc.Filename = server.URL+"/file", "data.dbn.zst"
			if err := download(testDownloadManager(server), tc.desc); err == nil {
				t.Error("download succeeded, want an error")
			}
			if files := filesUnder(t, root); len(files) != 0 {
				t.Errorf("files left behind: %v", files)
			}
		})
	}
}

// A failed download must not leave its temporary file behind.
func TestPerformDownload_RemovesTempFileOnHTTPError(t *testing.T) {
	server := newRecordingServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	})
	root := chdirToSubdir(t)
	if err := download(testDownloadManager(server), DownloadDesc{Url: server.URL + "/file", Filename: "data.dbn.zst",
		FileHash: sha256Hash("x"), Size: 1}); err == nil {
		t.Error("download succeeded, want an error")
	}
	if files := filesUnder(t, root); len(files) != 0 {
		t.Errorf("files left behind: %v", files)
	}
}

// A body served from a redirect target is held to the listed size and hash
// like any other.
func TestPerformDownload_VerifiesRedirectedBody(t *testing.T) {
	const listed = "the listed contents"
	other := newRecordingServer(t, true, serveBody("something else entirely, and longer than what was listed"))
	redirector := newRecordingServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/cdn/file", http.StatusFound)
	})
	root := chdirToSubdir(t)
	err := download(testDownloadManager(redirector), DownloadDesc{Url: redirector.URL + "/file", Filename: "a.dbn.zst",
		FileHash: sha256Hash(listed), Size: uint64(len(listed))})
	if err == nil {
		t.Error("download succeeded, want an error")
	}
	if files := filesUnder(t, root); len(files) != 0 {
		t.Errorf("files left behind: %v", files)
	}
}

// An empty file is still a valid download when the listing says so.
func TestPerformDownload_AcceptsListedEmptyFile(t *testing.T) {
	server := newRecordingServer(t, true, serveBody(""))
	chdirToSubdir(t)
	err := download(testDownloadManager(server), DownloadDesc{JobID: "JOB", Url: server.URL + "/file", Filename: "empty.json",
		FileHash: sha256Hash(""), Size: 0})
	if err != nil {
		t.Fatalf("performDownload: %v", err)
	}
	if info, err := os.Stat(filepath.Join("JOB", "empty.json")); err != nil || info.Size() != 0 {
		t.Errorf("JOB/empty.json: %v, %v; want an empty file", info, err)
	}
}

// blockingBody serves body, then holds the response open until the client
// goes away, so a download stays active until it is cancelled.
func blockingBody(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(body))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// cancelTestManager returns a manager with one download slot whose queue is
// driven by calling checkQueue directly.
func cancelTestManager(server *recordingServer) *DownloadManager {
	dm := testDownloadManager(server)
	dm.maxActiveDownloads = 1
	return dm
}

func batchFile(server *recordingServer, filename string, size uint64) dbn_hist.BatchFileDesc {
	return dbn_hist.BatchFileDesc{
		Filename: filename,
		Size:     size,
		Hash:     sha256Hash(strings.Repeat("x", int(size))),
		Urls:     map[string]string{"https": server.URL + "/v0/batch/download/job/" + filename},
	}
}

// waitForProgress reads progress messages until one satisfies match.
func waitForProgress(t *testing.T, dm *DownloadManager, match func(DownloadProgressMsg) bool) DownloadProgressMsg {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case msg := <-dm.ProgressChannel():
			if match(msg) {
				return msg
			}
		case <-timeout:
			t.Fatal("timed out waiting for a download progress message")
			return DownloadProgressMsg{}
		}
	}
}

func isTerminal(msg DownloadProgressMsg) bool {
	return msg.State != DownloadQueued && msg.State != DownloadActive
}

// A download leaves the active list before its final progress message is sent,
// so a caller that reacts to that message can queue the file again at once.
func TestFinalProgressFollowsCompletion(t *testing.T) {
	// The body does not match the listed hash, so the download fails.
	server := newRecordingServer(t, true, serveBody("w"))
	chdirToSubdir(t)
	dm := cancelTestManager(server)
	file := batchFile(server, "data.dbn.zst", 1)
	if !dm.QueueDownload("JOB", file) || !dm.checkQueue() {
		t.Fatal("download was not started")
	}

	// While the queue is locked the download cannot leave the active list, so
	// its final message must not arrive yet.
	dm.queueMtx.Lock()
	early := false
	deadline := time.After(300 * time.Millisecond)
wait:
	for {
		select {
		case msg := <-dm.ProgressChannel():
			if isTerminal(msg) {
				early = true
				break wait
			}
		case <-deadline:
			break wait
		}
	}
	dm.queueMtx.Unlock()
	if early {
		t.Fatal("the final progress message was sent while the download was still active")
	}

	waitForProgress(t, dm, isTerminal)
	if !dm.QueueDownload("JOB", file) {
		t.Error("could not queue the file again right after its final progress message")
	}
}

func TestCancelDownload_StopsActiveDownload(t *testing.T) {
	server := newRecordingServer(t, true, blockingBody("partial"))
	root := chdirToSubdir(t)
	dm := cancelTestManager(server)
	file := batchFile(server, "data.dbn.zst", 1000)

	if !dm.QueueDownload("JOB", file) || !dm.checkQueue() {
		t.Fatal("download was not started")
	}
	// Wait until part of the body has been written to disk.
	waitForProgress(t, dm, func(msg DownloadProgressMsg) bool {
		return msg.State == DownloadActive && msg.CurrentSize > 0
	})

	if !dm.CancelDownload("JOB", file) {
		t.Fatal("CancelDownload returned false for an active download")
	}
	msg := waitForProgress(t, dm, isTerminal)
	if msg.State != DownloadCancelled || msg.Error != nil {
		t.Errorf("final state = %q, error %v; want %q and no error", msg.State, msg.Error, DownloadCancelled)
	}
	if queued, active, past := dm.Counts(); queued != 0 || active != 0 || past != 1 {
		t.Errorf("Counts() = %d, %d, %d; want 0, 0, 1", queued, active, past)
	}
	// Downloads cannot be resumed, so the partial file is removed like a failed one.
	if files := filesUnder(t, root); len(files) != 0 {
		t.Errorf("files left behind: %v", files)
	}
}

// A download cancelled the moment it is activated, before any of it has been
// received, must still stop.
func TestCancelDownload_StopsJustActivatedDownload(t *testing.T) {
	server := newRecordingServer(t, true, blockingBody("partial"))
	root := chdirToSubdir(t)
	dm := cancelTestManager(server)
	file := batchFile(server, "data.dbn.zst", 1000)

	if !dm.QueueDownload("JOB", file) || !dm.checkQueue() {
		t.Fatal("download was not started")
	}
	if !dm.CancelDownload("JOB", file) {
		t.Fatal("CancelDownload returned false for an active download")
	}
	msg := waitForProgress(t, dm, isTerminal)
	if msg.State != DownloadCancelled || msg.Error != nil {
		t.Errorf("final state = %q, error %v; want %q and no error", msg.State, msg.Error, DownloadCancelled)
	}
	if files := filesUnder(t, root); len(files) != 0 {
		t.Errorf("files left behind: %v", files)
	}
}

func TestCancelDownload_QueuedDownloadNeverStarts(t *testing.T) {
	server := newRecordingServer(t, true, serveBody("x"))
	root := chdirToSubdir(t)
	dm := cancelTestManager(server)
	file := batchFile(server, "data.dbn.zst", 1)

	if !dm.QueueDownload("JOB", file) {
		t.Fatal("download was not queued")
	}
	if !dm.CancelDownload("JOB", file) {
		t.Fatal("CancelDownload returned false for a queued download")
	}
	msg := waitForProgress(t, dm, isTerminal)
	if msg.State != DownloadCancelled || msg.Error != nil || msg.Desc.Filename != file.Filename {
		t.Errorf("progress = %q %q, error %v; want %q for %q", msg.Desc.Filename, msg.State, msg.Error, DownloadCancelled, file.Filename)
	}
	if queued, active, past := dm.Counts(); queued != 0 || active != 0 || past != 1 {
		t.Errorf("Counts() = %d, %d, %d; want 0, 0, 1", queued, active, past)
	}
	if dm.checkQueue() {
		t.Error("a cancelled download was started")
	}
	if n := len(server.received()); n != 0 {
		t.Errorf("server got %d requests for a cancelled download, want 0", n)
	}
	if files := filesUnder(t, root); len(files) != 0 {
		t.Errorf("files created: %v", files)
	}
}

func TestCancelDownload_UnknownFile(t *testing.T) {
	server := newRecordingServer(t, true, serveBody("x"))
	dm := cancelTestManager(server)
	if !dm.QueueDownload("JOB", batchFile(server, "queued.dbn.zst", 1)) {
		t.Fatal("download was not queued")
	}
	if dm.CancelDownload("JOB", batchFile(server, "other.dbn.zst", 1)) {
		t.Error("CancelDownload of a file that was never queued returned true")
	}
	if dm.CancelDownloadByName("OTHERJOB", "queued.dbn.zst") {
		t.Error("CancelDownloadByName of another job's file returned true")
	}
	if queued, _, _ := dm.Counts(); queued != 1 {
		t.Errorf("queued downloads = %d, want 1", queued)
	}
}

func TestCancelDownload_CancelledCanBeRequeued(t *testing.T) {
	server := newRecordingServer(t, true, serveBody("x"))
	chdirToSubdir(t)
	dm := cancelTestManager(server)
	file := batchFile(server, "data.dbn.zst", 1)

	if !dm.QueueDownload("JOB", file) {
		t.Fatal("initial QueueDownload returned false")
	}
	if !dm.CancelDownload("JOB", file) {
		t.Fatal("CancelDownload returned false")
	}
	waitForProgress(t, dm, func(msg DownloadProgressMsg) bool {
		return msg.State == DownloadCancelled
	})

	// Re-queueing a cancelled download should succeed and complete.
	if !dm.QueueDownload("JOB", file) {
		t.Fatal("re-queueing a cancelled download returned false")
	}
	if !dm.checkQueue() {
		t.Fatal("re-queued download was not started")
	}
	msg := waitForProgress(t, dm, func(msg DownloadProgressMsg) bool {
		return msg.State == DownloadComplete || msg.State == DownloadFailed
	})
	if msg.State != DownloadComplete || msg.Error != nil {
		t.Fatalf("final state = %q, error = %v; want %q", msg.State, msg.Error, DownloadComplete)
	}
	if queued, active, past := dm.Counts(); queued != 0 || active != 0 || past != 1 {
		t.Errorf("Counts() = %d, %d, %d; want 0, 0, 1", queued, active, past)
	}
	// Completed downloads still cannot be queued again.
	if dm.QueueDownload("JOB", file) {
		t.Error("QueueDownload of a completed download returned true")
	}
}

func TestConcurrentDownloads_SeparateJobDirsAndUniqueTempFiles(t *testing.T) {
	const (
		body1 = `{"job":"JOB-1","schema":"trades"}`
		body2 = `{"job":"JOB-2","schema":"ohlcv-1s"}`
	)

	// Force both workers to stream concurrently by waiting until both requests
	// have written their first half before writing their second half.
	var arrived sync.WaitGroup
	arrived.Add(2)
	bothArrived := make(chan struct{})
	go func() {
		arrived.Wait()
		close(bothArrived)
	}()

	server := newRecordingServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		body := body1
		if strings.Contains(r.URL.Path, "JOB-2") {
			body = body2
		}
		mid := len(body) / 2
		_, _ = w.Write([]byte(body[:mid]))
		w.(http.Flusher).Flush()
		arrived.Done()
		<-bothArrived
		_, _ = w.Write([]byte(body[mid:]))
	})
	root := chdirToSubdir(t)

	dm := testDownloadManager(server)
	dm.maxActiveDownloads = 2

	file1 := dbn_hist.BatchFileDesc{
		Filename: "metadata.json",
		Size:     uint64(len(body1)),
		Hash:     sha256Hash(body1),
		Urls:     map[string]string{"https": server.URL + "/v0/batch/download/JOB-1/metadata.json"},
	}
	file2 := dbn_hist.BatchFileDesc{
		Filename: "metadata.json",
		Size:     uint64(len(body2)),
		Hash:     sha256Hash(body2),
		Urls:     map[string]string{"https": server.URL + "/v0/batch/download/JOB-2/metadata.json"},
	}

	if !dm.QueueDownload("JOB-1", file1) || !dm.QueueDownload("JOB-2", file2) {
		t.Fatal("failed to queue concurrent metadata.json downloads")
	}
	// Each call starts one queued download.
	for range 2 {
		if !dm.checkQueue() {
			t.Fatal("failed to start both downloads concurrently")
		}
	}

	completed := 0
	for completed < 2 {
		msg := waitForProgress(t, dm, isTerminal)
		if msg.State != DownloadComplete || msg.Error != nil {
			t.Fatalf("download for %s finished in state %q (err=%v), want %q", msg.Desc.JobID, msg.State, msg.Error, DownloadComplete)
		}
		completed++
	}

	got1, err := os.ReadFile(filepath.Join("JOB-1", "metadata.json"))
	if err != nil || string(got1) != body1 || sha256Hash(string(got1)) != file1.Hash {
		t.Fatalf("JOB-1/metadata.json = %q (err=%v), want %q", got1, err, body1)
	}
	got2, err := os.ReadFile(filepath.Join("JOB-2", "metadata.json"))
	if err != nil || string(got2) != body2 || sha256Hash(string(got2)) != file2.Hash {
		t.Fatalf("JOB-2/metadata.json = %q (err=%v), want %q", got2, err, body2)
	}
	if files := filesUnder(t, root); len(files) != 2 {
		t.Errorf("files under root = %v, want 2 published files and no leftover temp files", files)
	}
}

func TestPerformDownload_ConcurrentSameDestinationUsesUniqueTempFiles(t *testing.T) {
	bodyA := strings.Repeat("A", 4096)
	bodyB := strings.Repeat("B", 4096)

	var arrived sync.WaitGroup
	arrived.Add(2)
	bothArrived := make(chan struct{})
	go func() {
		arrived.Wait()
		close(bothArrived)
	}()

	server := newRecordingServer(t, true, func(w http.ResponseWriter, r *http.Request) {
		body := bodyA
		if strings.HasSuffix(r.URL.Path, "/b") {
			body = bodyB
		}
		_, _ = w.Write([]byte(body[:2048]))
		w.(http.Flusher).Flush()
		arrived.Done()
		<-bothArrived
		_, _ = w.Write([]byte(body[2048:]))
	})
	chdirToSubdir(t)
	dm := testDownloadManager(server)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tc := range []struct{ path, body string }{
		{"/a", bodyA},
		{"/b", bodyB},
	} {
		wg.Add(1)
		go func(path, body string) {
			defer wg.Done()
			desc := DownloadDesc{
				JobID:    "JOB-SAME",
				Url:      server.URL + path,
				Filename: "metadata.json",
				FileHash: sha256Hash(body),
				Size:     uint64(len(body)),
			}
			errs <- dm.performDownload(context.Background(), DownloadItem{
				Desc:     desc,
				DestFile: filepath.Join(desc.JobID, desc.Filename),
			})
		}(tc.path, tc.body)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent performDownload failed: %v", err)
		}
	}

	got, err := os.ReadFile(filepath.Join("JOB-SAME", "metadata.json"))
	if err != nil {
		t.Fatalf("reading published file: %v", err)
	}
	gotHash := sha256Hash(string(got))
	if gotHash != sha256Hash(bodyA) && gotHash != sha256Hash(bodyB) {
		t.Fatalf("published file hash %s matches neither transfer's hash (corrupted interleaved write)", gotHash)
	}
}
