package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runCommand(credentialsPath, stateDir, outDir string, start time.Time) (int, string, string) {
	var stdout, stderr bytes.Buffer
	status := run([]string{"sync", "-credentials", credentialsPath, "-state-dir", stateDir, "-out-dir", outDir,
		"-start", start.UTC().Format(time.RFC3339), "-main-device", "MainPhone"}, &stdout, &stderr)
	return status, stdout.String(), stderr.String()
}

func readState(t *testing.T, stateDir string) stateFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stateDir, "state.json"))
	if err != nil {
		t.Fatal("cannot read the state")
	}
	var state stateFile
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal("state is not JSON")
	}
	return state
}

func TestSyncWithoutStartExportsAllSettledDataAndRetriesFailedExec(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(21)
	oldEnd := now.Add(-72 * time.Hour).Unix()
	recentEnd := now.Add(-time.Hour).Unix()
	oldRow := testRow(1, "SyntheticPhone", "old", oldEnd-600, oldEnd, 3, pathBlob(oldEnd-600, oldEnd, intPtr(0), []uint64{0}, false))
	recentRow := testRow(1, "SyntheticPhone", "recent", recentEnd-600, recentEnd, 3, pathBlob(recentEnd-600, recentEnd, intPtr(0), []uint64{0}, false))
	runHealthyServers(t, testElement(1, 0, "SyntheticPhone", []segmentRow{oldRow, recentRow}, key, true))
	root := t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic@example.invalid", "synthetic-device", "synthetic-master"))
	stateDir := filepath.Join(root, "state")
	outDir := filepath.Join(root, "out")
	hook := filepath.Join(root, "hook.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var firstOut, firstErr bytes.Buffer
	status := run([]string{"sync", "-credentials", credentialsPath, "-state-dir", stateDir, "-out-dir", outDir, "-exec", hook}, &firstOut, &firstErr)
	if status != 1 {
		t.Fatalf("failed hook returned status %d stdout=%s stderr=%s", status, firstOut.String(), firstErr.String())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("failed hook saved state")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "archive", "index.json")); err != nil {
		t.Fatal("failed hook did not preserve the archive")
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var secondOut, secondErr bytes.Buffer
	status = run([]string{"sync", "-credentials", credentialsPath, "-state-dir", stateDir, "-out-dir", outDir, "-exec", hook}, &secondOut, &secondErr)
	if status != 0 {
		t.Fatalf("retry returned status %d: %s", status, secondErr.String())
	}
	if !strings.Contains(secondOut.String(), "output segments=1") {
		t.Fatalf("first successful retry did not export all settled data: %s", secondOut.String())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "state.json")); err != nil {
		t.Fatal("successful hook did not save state")
	}
	var thirdOut, thirdErr bytes.Buffer
	status = run([]string{"sync", "-credentials", credentialsPath, "-state-dir", stateDir, "-out-dir", outDir, "-exec", hook}, &thirdOut, &thirdErr)
	if status != 0 || !strings.Contains(thirdOut.String(), "output segments=0") {
		t.Fatalf("third run was not idempotent: status=%d stdout=%s stderr=%s", status, thirdOut.String(), thirdErr.String())
	}
}

func TestRunWritesFilesStateAndIsIdempotent(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(11)
	end := now.Add(-72 * time.Hour).Unix()
	startUnix := end - 3600
	row := testRow(1, "MainPhone-1", "segment-one", startUnix, end, 3, pathBlob(startUnix, end, intPtr(0), []uint64{0}, false))
	anchorEnd := now.Add(-24 * time.Hour).Unix()
	anchor := testRow(1, "MainPhone-1", "segment-anchor", anchorEnd-3600, anchorEnd, 3, pathBlob(anchorEnd-3600, anchorEnd, intPtr(0), []uint64{0}, false))
	element := testElement(1, 0, "MainPhone-1", []segmentRow{row, anchor}, key, true)
	runHealthyServers(t, element)
	root := t.TempDir()
	credentials := credentialsForTest(key, "secret-email-1001", "secret-android-1002", "secret-master-1003")
	credentialsPath := writeCredentialsFile(t, root, credentials)
	stateDir := filepath.Join(root, "state")
	outDir := filepath.Join(root, "out")
	start := now.Add(-10 * 24 * time.Hour)
	status, stdout, stderr := runCommand(credentialsPath, stateDir, outDir, start)
	if status != 0 {
		t.Fatalf("first run returned status %d", status)
	}
	if !strings.Contains(stdout, "device database=1 model=MainPhone-1 entries=2") || !strings.Contains(stdout, "output segments=1 devices=1") {
		t.Fatal("first run summary is wrong")
	}
	firstDate := time.Unix(startUnix, 0).UTC().Format("2006-01-02")
	lastDate := time.Unix(end, 0).UTC().Format("2006-01-02")
	fileName := "Timeline-" + firstDate + "-" + lastDate + "-" + now.UTC().Format("20060102T150405Z") + ".json"
	files := outputFiles(t, outDir)
	if len(files) != 1 || files[0] != fileName {
		t.Fatal("first run output files are wrong")
	}
	for _, file := range []string{filepath.Join(outDir, fileName), filepath.Join(stateDir, "state.json")} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("output file mode is not 0600")
		}
	}
	importData, err := os.ReadFile(filepath.Join(outDir, fileName))
	if err != nil {
		t.Fatal("cannot read import file")
	}
	var document map[string]any
	if err := json.Unmarshal(importData, &document); err != nil {
		t.Fatal("import file is not JSON")
	}
	segments, ok := document["semanticSegments"].([]any)
	if !ok || len(segments) != 1 {
		t.Fatal("import file has the wrong segment count")
	}
	state := readState(t, stateDir)
	if state["1"].Model != "MainPhone-1" || state["1"].LastRun != "2026-12-25" {
		t.Fatal("state has wrong model or last_run")
	}
	expectedSent := time.Unix(end, 0).UTC().Format(time.RFC3339)
	if state["1"].SentUntil != expectedSent {
		t.Fatal("state has wrong sent_until")
	}
	logs := stdout + stderr
	for _, forbidden := range []string{
		credentials.Email,
		credentials.AndroidID,
		credentials.MasterToken,
		credentials.Key,
		"synthetic-auth-token",
		testCoordinate,
		testPlaceID,
	} {
		if strings.Contains(logs, forbidden) {
			t.Fatal("a secret or coordinate appeared in the logs")
		}
	}
	if err := os.Remove(filepath.Join(outDir, fileName)); err != nil {
		t.Fatal("cannot remove first import file")
	}
	status, stdout, stderr = runCommand(credentialsPath, stateDir, outDir, start)
	if status != 0 || !strings.Contains(stdout, "nothing new") {
		t.Fatalf("second run returned status %d", status)
	}
	if !strings.Contains(stdout, "output segments=0 devices=1") {
		t.Fatal("second run did not report no new output")
	}
	files = outputFiles(t, outDir)
	if len(files) != 0 {
		t.Fatal("second run wrote an import file")
	}
	if strings.Contains(stdout+stderr, testCoordinate) {
		t.Fatal("a coordinate appeared in the second run logs")
	}
}

func TestRunOldBackupReturnsStatus3AfterWriting(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(12)
	end := now.Add(-10 * 24 * time.Hour).Unix()
	startUnix := end - 3600
	row := testRow(1, "MainPhone-1", "old", startUnix, end, 3, pathBlob(startUnix, end, intPtr(0), []uint64{0}, false))
	newestEnd := now.Add(-8 * 24 * time.Hour).Unix()
	newest := testRow(1, "MainPhone-1", "newest", newestEnd-3600, newestEnd, 3, pathBlob(newestEnd-3600, newestEnd, intPtr(0), []uint64{0}, false))
	element := testElement(1, 0, "MainPhone-1", []segmentRow{row, newest}, key, true)
	runHealthyServers(t, element)
	root := t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic-email", "synthetic-android", "synthetic-master"))
	stateDir := filepath.Join(root, "state")
	outDir := filepath.Join(root, "out")
	status, stdout, stderr := runCommand(credentialsPath, stateDir, outDir, now.Add(-20*24*time.Hour))
	if status != 3 {
		t.Fatalf("old backup returned status %d", status)
	}
	date := time.Unix(newestEnd, 0).UTC().Format("2006-01-02")
	expected := "the phone has sent no backup since " + date + ": check Google Maps > Timeline > cloud symbol > Backup"
	if !strings.Contains(stderr, expected) {
		t.Fatal("old backup message is wrong")
	}
	if !strings.Contains(stdout, "output segments=1 devices=1") {
		t.Fatal("old backup did not import available data")
	}
	files := outputFiles(t, outDir)
	if len(files) != 1 {
		t.Fatal("old backup did not write the output file")
	}
}

func TestRunWithoutUsableSegmentsWritesOnlyState(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(17)
	unusableEnd := now.Add(-72 * time.Hour)
	newestEnd := now.Add(-time.Hour)
	unusable := testRow(1, "MainPhone-1", "missing-place", unusableEnd.Add(-time.Minute).Unix(), unusableEnd.Unix(), 1, visitBlobWithoutPlace(unusableEnd.Add(-time.Minute).Unix(), unusableEnd.Unix(), intPtr(0)))
	newest := testRow(1, "MainPhone-1", "unsettled", newestEnd.Add(-time.Minute).Unix(), newestEnd.Unix(), 1, visitBlob(newestEnd.Add(-time.Minute).Unix(), newestEnd.Unix(), intPtr(0), false))
	element := testElement(1, 0, "MainPhone-1", []segmentRow{unusable, newest}, key, true)
	runHealthyServers(t, element)

	root := t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic-email", "synthetic-android", "synthetic-master"))
	outDir := filepath.Join(root, "out")
	status, stdout, stderr := runCommand(credentialsPath, filepath.Join(root, "state"), outDir, now.Add(-30*24*time.Hour))
	if status != 0 {
		t.Fatalf("run without usable segments returned status %d: %s", status, stderr)
	}
	if !strings.Contains(stdout, "output segments=0 devices=1") {
		t.Fatal("run without usable segments did not report no output")
	}
	if len(outputFiles(t, outDir)) != 0 {
		t.Fatal("run without usable segments wrote an import file")
	}
	state := readState(t, filepath.Join(root, "state"))
	if state["1"].SentUntil != unusableEnd.UTC().Format(time.RFC3339) {
		t.Fatal("sent_until did not advance past the segment without coordinates")
	}
}

func TestRunWrongKeyLeavesNoFilesAndLeaksNothing(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	serverKey := newTestKey(13)
	clientKey := newTestKey(14)
	end := now.Add(-72 * time.Hour).Unix()
	row := testRow(1, "MainPhone-1", "segment", end-60, end, 3, pathBlob(end-60, end, intPtr(0), []uint64{0}, false))
	element := testElement(1, 0, "MainPhone-1", []segmentRow{row}, serverKey, true)
	frame := grpcFrame(t, batchResponse(nil, element), false)
	token := "secret-token-2001"
	const serverBody = "server-secret-2002"
	startOAuthTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, "Auth="+token+"\n")
	})
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame)
	})
	root := t.TempDir()
	creds := credentialsForTest(clientKey, "secret-email-2003", "secret-android-2004", "secret-master-2005")
	credentialsPath := writeCredentialsFile(t, root, creds)
	stateDir := filepath.Join(root, "state")
	outDir := filepath.Join(root, "out")
	status, stdout, stderr := runCommand(credentialsPath, stateDir, outDir, now.Add(-10*24*time.Hour))
	if status != 1 {
		t.Fatalf("wrong key returned status %d", status)
	}
	if !strings.Contains(stderr, "wrong key or new key epoch: a new login is necessary") {
		t.Fatal("wrong key message is missing")
	}
	if stdout != "" {
		t.Fatal("wrong key wrote standard output")
	}
	if files := outputFiles(t, outDir); len(files) != 0 {
		t.Fatal("wrong key left output files")
	}
	if index, err := readArchiveIndex(stateDir); err != nil || len(index.Entries) != 2 || index.Entries[0].Envelope == index.Entries[1].Envelope {
		t.Fatal("a message that cannot be decrypted was not archived")
	}
	logs := stdout + stderr
	for _, forbidden := range []string{
		creds.Email,
		creds.AndroidID,
		creds.MasterToken,
		creds.Key,
		token,
		serverBody,
		testCoordinate,
		testPlaceID,
	} {
		if strings.Contains(logs, forbidden) {
			t.Fatal("wrong key run leaked a secret or coordinate")
		}
	}
}

func TestRunEmptySyncReturnsStatus1WithoutFiles(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(15)
	runHealthyServers(t)
	root := t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic-email", "synthetic-android", "synthetic-master"))
	outDir := filepath.Join(root, "out")
	status, stdout, stderr := runCommand(credentialsPath, filepath.Join(root, "state"), outDir, now.Add(-10*24*time.Hour))
	if status != 1 {
		t.Fatalf("empty sync returned status %d", status)
	}
	if !strings.Contains(stderr, "zero segments") {
		t.Fatal("empty sync did not report zero segments")
	}
	if stdout != "" || len(outputFiles(t, outDir)) != 0 {
		t.Fatal("empty sync wrote output")
	}
}

func TestRunServerErrorDoesNotLeakBody(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(16)
	startOAuthTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, "Auth=secret-token-3001\n")
	})
	secretBody := "server-secret-3002 " + testCoordinate + " " + testPlaceID
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, secretBody, http.StatusInternalServerError)
	})
	root := t.TempDir()
	creds := credentialsForTest(key, "secret-email-3003", "secret-android-3004", "secret-master-3005")
	credentialsPath := writeCredentialsFile(t, root, creds)
	outDir := filepath.Join(root, "out")
	status, stdout, stderr := runCommand(credentialsPath, filepath.Join(root, "state"), outDir, now.Add(-10*24*time.Hour))
	if status != 1 {
		t.Fatalf("server error returned status %d", status)
	}
	if !strings.Contains(stderr, "HTTP status 500") {
		t.Fatal("server error did not report the status code")
	}
	logs := stdout + stderr
	for _, forbidden := range []string{"server-secret-3002", "secret-token-3001", creds.Email, creds.AndroidID, creds.MasterToken, base64.StdEncoding.EncodeToString(key), testCoordinate, testPlaceID} {
		if strings.Contains(logs, forbidden) {
			t.Fatal("server error leaked a secret or coordinate")
		}
	}
	if len(outputFiles(t, outDir)) != 0 {
		t.Fatal("server error left output files")
	}
}

func TestFailedOutputWriteLeavesNoStateAndNoFiles(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(18)
	end := now.Add(-130 * time.Hour).Unix()
	row := testRow(1, "MainPhone-1", "old", end-60, end, 3, pathBlob(end-60, end, intPtr(0), []uint64{0}, false))
	newest := testRow(1, "MainPhone-1", "new", end+259200, end+259260, 3, pathBlob(end+259200, end+259260, intPtr(0), []uint64{0}, false))
	runHealthyServers(t, testElement(1, 0, "MainPhone-1", []segmentRow{row, newest}, key, true))
	root := t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic-email", "synthetic-android", "synthetic-master"))
	outDir := filepath.Join(root, "out")
	if err := os.WriteFile(outDir, []byte("a file, not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	status, _, stderr := runCommand(credentialsPath, stateDir, outDir, now.Add(-10*24*time.Hour))
	if status != 1 || !strings.Contains(stderr, "cannot create parent directory") {
		t.Fatal("a failed write was not reported", status, stderr)
	}
	if entries := outputFiles(t, stateDir); len(entries) != 1 || entries[0] != "archive" {
		t.Fatalf("only the archive may be there: %v", entries)
	}
}
