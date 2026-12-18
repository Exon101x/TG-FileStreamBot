package routes

import (
	"EverythingSuckz/fsb/internal/bot"
	"EverythingSuckz/fsb/internal/stream"
	"EverythingSuckz/fsb/internal/types"
	"EverythingSuckz/fsb/internal/utils"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/celestix/gotgproto"
	"github.com/gotd/td/tg"
	range_parser "github.com/quantumsheep/range-parser"
	"go.uber.org/zap"

	"github.com/gin-gonic/gin"
)

var log *zap.Logger

const (
	photoChunkSize = 1024 * 1024
	maxPhotoSize   = 20 * 1024 * 1024
)

func (e *allRoutes) LoadHome(r *Route) {
	log = e.log.Named("Stream")
	defer log.Info("Loaded stream route")
	r.Engine.GET("/stream/:messageID", getStreamRoute)
}

func contentDisposition(disposition, filename string) string {
	if filename == "" {
		return disposition
	}
	value := mime.FormatMediaType(disposition, map[string]string{"filename": filename})
	if value == "" {
		return disposition
	}
	return value
}

func downloadPhoto(ctx context.Context, client *gotgproto.Client, location tg.InputFileLocationClass) ([]byte, error) {
	var data bytes.Buffer
	for offset := int64(0); ; {
		res, err := client.API().UploadGetFile(ctx, &tg.UploadGetFileRequest{
			Location: location,
			Offset:   offset,
			Limit:    photoChunkSize,
		})
		if err != nil {
			return nil, err
		}
		result, ok := res.(*tg.UploadFile)
		if !ok {
			return nil, fmt.Errorf("unexpected photo response type %T", res)
		}
		chunk := result.GetBytes()
		if len(chunk) == 0 {
			break
		}
		data.Write(chunk)
		if data.Len() > maxPhotoSize {
			return nil, fmt.Errorf("photo is larger than %d bytes", maxPhotoSize)
		}
		offset += int64(len(chunk))
		if len(chunk) < photoChunkSize {
			break
		}
	}
	return data.Bytes(), nil
}

func getStreamRoute(ctx *gin.Context) {
	w := ctx.Writer
	r := ctx.Request

	if !allowStreamRequest(r.RemoteAddr) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}

	messageIDParm := ctx.Param("messageID")
	messageID, err := strconv.Atoi(messageIDParm)
	if err != nil || messageID <= 0 {
		http.Error(w, "invalid messageID", http.StatusBadRequest)
		return
	}

	authHash := ctx.Query("hash")
	if authHash == "" {
		http.Error(w, "missing hash param", http.StatusBadRequest)
		return
	}
	if !utils.IsValidHash(authHash) {
		http.Error(w, "invalid hash", http.StatusBadRequest)
		return
	}

	worker := bot.GetNextWorker()
	if worker == nil {
		http.Error(w, "no worker available", http.StatusServiceUnavailable)
		return
	}

	file, err := utils.TimeFuncWithResult(log, "FileFromMessage", func() (*types.File, error) {
		return utils.FileFromMessage(r.Context(), worker.Client, messageID)
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	expectedHash := utils.PackFile(
		messageID,
		file.FileName,
		file.FileSize,
		file.MimeType,
		file.ID,
	)
	if !utils.CheckHash(authHash, expectedHash) {
		http.Error(w, "invalid hash", http.StatusBadRequest)
		return
	}

	// for photo messages
	if file.IsPhoto {
		fileBytes, err := downloadPhoto(r.Context(), worker.Client, file.Location)
		if err != nil {
			log.Error("Failed to download photo", zap.Error(err))
			http.Error(w, "failed to download photo", http.StatusInternalServerError)
			return
		}
		mimeType := file.MimeType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		ctx.Header("Content-Type", mimeType)
		ctx.Header("Content-Disposition", contentDisposition("inline", file.FileName))
		ctx.Header("Content-Length", strconv.Itoa(len(fileBytes)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		ctx.Data(http.StatusOK, mimeType, fileBytes)
		return
	}

	if file.FileSize <= 0 {
		http.Error(w, "file is empty", http.StatusBadRequest)
		return
	}

	var start, end int64
	status := http.StatusOK
	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" {
		start = 0
		end = file.FileSize - 1
	} else {
		ranges, err := range_parser.Parse(file.FileSize, rangeHeader)
		if err != nil || len(ranges) == 0 {
			http.Error(w, "invalid range", http.StatusBadRequest)
			return
		}
		start = ranges[0].Start
		end = ranges[0].End
		status = http.StatusPartialContent
	}
	if start < 0 || end < start || end >= file.FileSize {
		http.Error(w, "invalid range", http.StatusBadRequest)
		return
	}

	contentLength := end - start + 1
	mimeType := file.MimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	disposition := "inline"
	if ctx.Query("d") == "true" {
		disposition = "attachment"
	}

	var pipe io.ReadCloser
	if r.Method != http.MethodHead {
		refresh := func(refreshCtx context.Context) (tg.InputFileLocationClass, error) {
			utils.InvalidateFileCache(messageID, worker.Client.Self.ID)
			freshFile, err := utils.FileFromMessage(refreshCtx, worker.Client, messageID)
			if err != nil {
				return nil, err
			}
			return freshFile.Location, nil
		}
		pipe, err = stream.NewStreamPipe(r.Context(), worker.Client, file.Location, start, end, log, refresh)
		if err != nil {
			log.Error("Failed to create stream pipe", zap.Error(err))
			http.Error(w, "failed to start stream", http.StatusInternalServerError)
			return
		}
		defer pipe.Close()
	}

	ctx.Header("Accept-Ranges", "bytes")
	if rangeHeader != "" {
		ctx.Header("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, file.FileSize))
		log.Info("Content-Range", zap.Int64("start", start), zap.Int64("end", end), zap.Int64("fileSize", file.FileSize))
	}
	ctx.Header("Content-Type", mimeType)
	ctx.Header("Content-Length", strconv.FormatInt(contentLength, 10))
	ctx.Header("Content-Disposition", contentDisposition(disposition, file.FileName))

	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.CopyN(w, pipe, contentLength); err != nil {
		if !utils.IsClientDisconnectError(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			log.Error("Error while copying stream", zap.Error(err))
		}
	}
}
