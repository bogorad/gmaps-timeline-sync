package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestOAuthClientUsesHTTP11(t *testing.T) {
	transport, ok := oauthHTTPClient().Transport.(*http.Transport)
	if !ok {
		t.Fatal("OAuth client has the wrong transport")
	}
	if transport.ForceAttemptHTTP2 {
		t.Fatal("OAuth transport enables HTTP/2")
	}
	if transport.TLSClientConfig == nil || len(transport.TLSClientConfig.NextProtos) != 1 || transport.TLSClientConfig.NextProtos[0] != "http/1.1" {
		t.Fatal("OAuth transport does not require ALPN http/1.1")
	}
}

func TestOAuthTokenRequest(t *testing.T) {
	creds := credentials{
		Email:       "synthetic-email@example.invalid",
		AndroidID:   "synthetic-android-id",
		MasterToken: "synthetic-master-token",
		Key:         "synthetic-key",
	}
	expected := map[string]string{
		"accountType":                  "HOSTED_OR_GOOGLE",
		"Email":                        creds.Email,
		"has_permission":               "1",
		"EncryptedPasswd":              creds.MasterToken,
		"service":                      "oauth2:https://www.googleapis.com/auth/webhistory",
		"source":                       "android",
		"androidId":                    creds.AndroidID,
		"app":                          "com.google.android.gms",
		"client_sig":                   "38918a453d07199354f8b19af05ec6562ced5788",
		"device_country":               "us",
		"operatorCountry":              "us",
		"lang":                         "en",
		"sdk_version":                  "17",
		"google_play_services_version": "240913000",
	}
	startOAuthTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			t.Error("OAuth request is not POST")
		}
		if request.ProtoMajor != 1 || request.ProtoMinor != 1 {
			t.Error("OAuth request is not HTTP/1.1")
		}
		if request.TLS == nil || request.TLS.NegotiatedProtocol != "http/1.1" {
			t.Error("OAuth request did not negotiate ALPN http/1.1")
		}
		if request.Header.Get("User-Agent") != "GoogleAuth/1.4" {
			t.Error("OAuth User-Agent is wrong")
		}
		if !strings.HasPrefix(request.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			t.Error("OAuth content type is wrong")
		}
		if err := request.ParseForm(); err != nil {
			t.Error("OAuth body is not a form")
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		if len(request.PostForm) != len(expected) {
			t.Error("OAuth form has the wrong number of fields")
		}
		for key, value := range expected {
			if request.PostForm.Get(key) != value {
				t.Errorf("OAuth form field %s is wrong", key)
			}
		}
		_, _ = io.WriteString(writer, "Auth=synthetic-auth-token\nExpiresIn=3600\n")
	})
	token, err := oauthToken(testContext(t), creds)
	if err != nil {
		t.Fatal("OAuth request failed")
	}
	if token != "synthetic-auth-token" {
		t.Fatal("OAuth token was not returned")
	}
}

func TestOAuthTokenErrorRequiresNewLogin(t *testing.T) {
	startOAuthTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, "Error=BadAuthentication\nAuth=must-not-be-logged\n")
	})
	_, err := oauthToken(testContext(t), credentials{})
	if err == nil {
		t.Fatal("OAuth Error was accepted")
	}
	message := err.Error()
	if !strings.Contains(message, "new login is necessary") || !strings.Contains(message, "README") {
		t.Fatal("OAuth Error does not point to a new login and the README")
	}
	if strings.Contains(message, "BadAuthentication") || strings.Contains(message, "must-not-be-logged") {
		t.Fatal("OAuth Error leaked the server response")
	}
}

func TestDownloadPagingPlainGzipAndTrailer(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	setTestClock(t, now)
	key := newTestKey(1)
	end := now.Add(-72 * time.Hour).Unix()
	row0 := testRow(1, "MainPhone-1", "first", end-3600, end, 3, pathBlob(end-3600, end, intPtr(0), []uint64{0}, false))
	row1 := testRow(1, "MainPhone-1", "second", end-7200, end-3600, 3, pathBlob(end-7200, end-3600, intPtr(0), []uint64{0}, false))
	element0 := testElement(1, 0, "MainPhone-1", []segmentRow{row0}, key, true)
	element1 := testElement(1, 1, "MainPhone-1", []segmentRow{row1}, key, true)
	pageOne := grpcFrame(t, batchResponse([]byte("page-two"), element0), false)
	pageTwo := grpcFrame(t, batchResponse(nil, element1), true)
	var requests atomic.Int32
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		number := requests.Add(1)
		if request.Method != http.MethodPost || request.ProtoMajor != 2 {
			t.Error("download request is not HTTP/2 POST")
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		if request.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Error("download request has no bearer token")
		}
		if request.Header.Get("Content-Type") != "application/grpc" {
			t.Error("download request content type is wrong")
		}
		token := decodeRequestPageToken(t, request)
		switch number {
		case 1:
			if len(token) != 0 {
				t.Error("first page request has a page token")
			}
			writer.Header().Set("Trailer", "grpc-status")
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(pageOne)
			writer.Header().Set("grpc-status", "0")
		case 2:
			if string(token) != "page-two" {
				t.Error("second page request has the wrong page token")
			}
			writer.Header().Set("grpc-encoding", "gzip")
			writer.Header().Set("grpc-status", "0")
			_, _ = writer.Write(pageTwo)
		default:
			http.Error(writer, "too many pages", http.StatusBadRequest)
		}
	})
	result, err := download(testContext(t), "synthetic-token", key, now)
	if err != nil {
		t.Fatalf("paging download failed: %v", err)
	}
	if result.Pages != 2 || requests.Load() != 2 {
		t.Fatalf("paging count is wrong: pages=%d requests=%d", result.Pages, requests.Load())
	}
	if len(result.Snapshots) != 2 {
		t.Fatalf("snapshot count is wrong: %d", len(result.Snapshots))
	}
	rows := 0
	for _, item := range result.Snapshots {
		rows += len(item.Rows)
	}
	if rows != 2 {
		t.Fatalf("row count is wrong: %d", rows)
	}
	if !result.Blocks[1][0] || !result.Blocks[1][1] {
		t.Fatal("block metadata is incomplete")
	}
}

func TestDownloadRejectsNonZeroGRPCStatus(t *testing.T) {
	frame := grpcFrame(t, batchResponse(nil), false)
	for _, location := range []string{"header", "trailer"} {
		t.Run(location, func(t *testing.T) {
			startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.ProtoMajor != 2 {
					t.Error("download request is not HTTP/2")
				}
				if location == "header" {
					writer.Header().Set("grpc-status", "13")
					_, _ = writer.Write(frame)
					return
				}
				writer.Header().Set("Trailer", "grpc-status")
				writer.WriteHeader(http.StatusOK)
				_, _ = writer.Write(frame)
				writer.Header().Set("grpc-status", "13")
			})
			_, err := download(testContext(t), "synthetic-token", newTestKey(1), time.Now())
			if err == nil || !strings.Contains(err.Error(), "status 13") {
				t.Fatal("non-zero gRPC status was not rejected")
			}
		})
	}
}

func TestDownloadRejectsRepeatedPageToken(t *testing.T) {
	frame := grpcFrame(t, batchResponse([]byte("same")), false)
	var requests atomic.Int32
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame)
	})
	_, err := download(testContext(t), "synthetic-token", newTestKey(1), time.Now())
	if err == nil || !strings.Contains(err.Error(), "repeated a page token") {
		t.Fatal("repeated page token was not rejected")
	}
	if requests.Load() != 2 {
		t.Fatalf("repeated token made %d requests", requests.Load())
	}
}

func TestGRPCFramesPlainGzipAndCut(t *testing.T) {
	plainFrame := grpcFrame(t, []byte("abc"), false)
	plain, err := grpcFrames(plainFrame, "identity")
	if err != nil || len(plain) != 1 || string(plain[0]) != "abc" {
		t.Fatal("plain gRPC frame failed")
	}
	gzipFrame := grpcFrame(t, []byte("abc"), true)
	compressed, err := grpcFrames(gzipFrame, "gzip")
	if err != nil || len(compressed) != 1 || string(compressed[0]) != "abc" {
		t.Fatal("gzip gRPC frame failed")
	}
	if _, err := grpcFrames(gzipFrame, "identity"); err == nil {
		t.Fatal("compressed frame without gzip encoding was accepted")
	}
	for _, body := range [][]byte{
		plainFrame[:3],
		append([]byte{0, 0, 0, 0, 5}, []byte("abc")...),
		append(append([]byte(nil), plainFrame...), byte(0)),
	} {
		if _, err := grpcFrames(body, "identity"); err == nil {
			t.Fatal("cut or trailing gRPC frame was accepted")
		}
	}
}

func TestDownloadRejectsCutFrame(t *testing.T) {
	frame := grpcFrame(t, batchResponse(nil), false)
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame[:len(frame)-1])
	})
	_, err := download(testContext(t), "synthetic-token", newTestKey(1), time.Now())
	if err == nil || !strings.Contains(err.Error(), "cut gRPC frame") {
		t.Fatal("cut response frame was not rejected")
	}
}

func TestDownloadRejectsWrongKey(t *testing.T) {
	now := time.Now()
	keyA := newTestKey(1)
	keyB := newTestKey(2)
	end := now.Add(-72 * time.Hour).Unix()
	row := testRow(1, "MainPhone-1", "segment", end-60, end, 3, pathBlob(end-60, end, intPtr(0), []uint64{0}, false))
	element := testElement(1, 0, "MainPhone-1", []segmentRow{row}, keyA, true)
	frame := grpcFrame(t, batchResponse(nil, element), false)
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame)
	})
	_, err := download(testContext(t), "synthetic-token", keyB, now)
	if err == nil || err.Error() != "wrong key or new key epoch: a new login is necessary" {
		t.Fatal("wrong key did not return the required message")
	}
	if strings.Contains(err.Error(), testCoordinate) || strings.Contains(err.Error(), testPlaceID) {
		t.Fatal("wrong key error leaked location data")
	}
}

func TestDownloadRejectsItemErrorWithoutLeakingDetail(t *testing.T) {
	detail := []byte("secret-detail " + testCoordinate + " " + testPlaceID)
	frame := grpcFrame(t, itemErrorResponse(detail), false)
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame)
	})
	_, err := download(testContext(t), "synthetic-token", newTestKey(1), time.Now())
	if err == nil || !strings.Contains(err.Error(), "item error") {
		t.Fatal("item error was not rejected")
	}
	if strings.Contains(err.Error(), "secret-detail") || strings.Contains(err.Error(), testCoordinate) || strings.Contains(err.Error(), testPlaceID) {
		t.Fatal("item error leaked server detail")
	}
}

func TestDownloadRequiresHTTP2(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(grpcFrame(t, batchResponse(nil), false))
	}))
	defer server.Close()
	oldEndpoint := syncEndpoint
	oldClient := syncHTTPClient
	syncEndpoint = server.URL
	syncHTTPClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() {
		syncEndpoint = oldEndpoint
		syncHTTPClient = oldClient
	})
	_, err := download(testContext(t), "synthetic-token", newTestKey(1), time.Now())
	if err == nil || !strings.Contains(err.Error(), "HTTP/2") {
		t.Fatal("HTTP/1.1 download was accepted")
	}
}
