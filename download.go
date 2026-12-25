package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	dataType      = 79
	maxPages      = 200
	maxAnswerSize = 64 << 20
)

var syncEndpoint = testEndpoint("GMAPS_TIMELINE_SYNC_URL", "https://geller-pa.googleapis.com/geller.oneplatform.GellerService/BatchSync")
var syncHTTPClient = func() *http.Client {
	return &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true}}
}

var currentTime = time.Now

func download(ctx context.Context, token string, key []byte, started time.Time) (syncResult, error) {
	result := syncResult{Blocks: map[uint64]map[int64]bool{}}
	pageToken := []byte(nil)
	seenTokens := map[string]bool{}
	client := syncHTTPClient()
	for page := 1; ; page++ {
		if page > maxPages {
			return result, fmt.Errorf("download has more than %d pages", maxPages)
		}
		if currentTime().After(started.Add(10 * time.Minute)) {
			return result, fmt.Errorf("download took more than 10 minutes")
		}
		requestBody := buildDownloadRequest(pageToken)
		framed := append([]byte{0, 0, 0, 0, 0}, requestBody...)
		binary.BigEndian.PutUint32(framed[1:5], uint32(len(requestBody)))
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, syncEndpoint, bytes.NewReader(framed))
		if err != nil {
			return result, fmt.Errorf("cannot make download request")
		}
		req.Header.Set("Content-Type", "application/grpc")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Grpc-Accept-Encoding", "identity,gzip")
		req.Header.Set("Te", "trailers")
		response, err := client.Do(req)
		if err != nil {
			return result, fmt.Errorf("download request failed")
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, maxAnswerSize+1))
		response.Body.Close()
		if readErr != nil {
			return result, fmt.Errorf("cannot read download response")
		}
		if len(body) > maxAnswerSize {
			return result, fmt.Errorf("download response is larger than 64 MiB")
		}
		result.Raw = append(result.Raw, body)
		if response.StatusCode != http.StatusOK {
			return result, fmt.Errorf("download failed with HTTP status %d", response.StatusCode)
		}
		// The test server on the loopback address speaks HTTP/1.1.
		if response.ProtoMajor != 2 && !strings.HasPrefix(syncEndpoint, "http://127.0.0.1:") {
			return result, fmt.Errorf("download did not use HTTP/2")
		}
		if err := checkGRPCStatus(response); err != nil {
			return result, err
		}
		frames, err := grpcFrames(body, response.Header.Get("grpc-encoding"))
		if err != nil {
			return result, err
		}
		if len(frames) == 0 {
			return result, fmt.Errorf("download returned no gRPC frames")
		}
		var next []byte
		for _, frame := range frames {
			message, err := parseWire(frame)
			if err != nil {
				return result, fmt.Errorf("download response is not valid protobuf")
			}
			result.Envelope = append(result.Envelope, envelopeOf(frame)...)
			nextPage := collectResponse(message, key, &result)
			if len(next) == 0 && len(nextPage) > 0 {
				next = nextPage
			}
		}
		result.Pages = page
		if len(next) == 0 {
			break
		}
		if currentTime().After(started.Add(10 * time.Minute)) {
			return result, fmt.Errorf("download took more than 10 minutes")
		}
		pageToken = next
		tokenKey := string(pageToken)
		if seenTokens[tokenKey] {
			return result, fmt.Errorf("server repeated a page token")
		}
		seenTokens[tokenKey] = true
	}
	return result, result.Err
}

func buildDownloadRequest(pageToken []byte) []byte {
	item := fieldVarint(1, dataType)
	if len(pageToken) > 0 {
		item = append(item, fieldBytes(3, pageToken)...)
	}
	body := fieldBytes(1, item)
	return append(body, fieldString(2, "SEMANTICLOCATION")...)
}

func checkGRPCStatus(response *http.Response) error {
	for _, value := range []string{
		strings.TrimSpace(response.Header.Get("grpc-status")),
		strings.TrimSpace(response.Trailer.Get("grpc-status")),
	} {
		if value == "" {
			continue
		}
		status, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return fmt.Errorf("gRPC download failed with an invalid status")
		}
		if status != 0 {
			return fmt.Errorf("gRPC download failed with status %d", status)
		}
	}
	return nil
}

func grpcFrames(data []byte, encoding string) ([][]byte, error) {
	frames := make([][]byte, 0, 1)
	total := 0
	for pos := 0; pos < len(data); {
		if len(data)-pos < 5 {
			return nil, fmt.Errorf("cut gRPC frame")
		}
		compressed := data[pos]
		length := uint64(binary.BigEndian.Uint32(data[pos+1 : pos+5]))
		pos += 5
		if length > uint64(len(data)-pos) {
			return nil, fmt.Errorf("cut gRPC frame")
		}
		payload := data[pos : pos+int(length)]
		pos += int(length)
		switch compressed {
		case 0:
		case 1:
			if !strings.Contains(encoding, "gzip") {
				return nil, fmt.Errorf("unsupported gRPC compression")
			}
			reader, err := gzip.NewReader(bytes.NewReader(payload))
			if err != nil {
				return nil, fmt.Errorf("cannot decompress gRPC frame")
			}
			remaining := maxAnswerSize - total
			if remaining < 0 {
				return nil, fmt.Errorf("download response is larger than 64 MiB after decompression")
			}
			payload, err = io.ReadAll(io.LimitReader(reader, int64(remaining)+1))
			reader.Close()
			if err != nil || len(payload) > remaining {
				return nil, fmt.Errorf("cannot decompress gRPC frame")
			}
		default:
			return nil, fmt.Errorf("unsupported gRPC frame flag")
		}
		if len(payload) > maxAnswerSize-total {
			return nil, fmt.Errorf("download response is larger than 64 MiB after decompression")
		}
		total += len(payload)
		frames = append(frames, payload)
	}
	return frames, nil
}
