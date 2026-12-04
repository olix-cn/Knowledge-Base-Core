package handler

import (
	"context"
	"io"
	"mime/multipart"
	"net/http"

	"github.com/gin-gonic/gin"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/types/interfaces"
)

func errorCapture() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if len(c.Errors) == 0 {
			return
		}
		err := c.Errors.Last().Err
		if appErr, ok := err.(*apperrors.AppError); ok {
			c.JSON(appErr.HTTPCode, gin.H{"error": appErr.Message})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

type stubResourceFileService struct {
	interfaces.FileService
	url string
}

func (s *stubResourceFileService) GetFileURL(context.Context, string) (string, error) {
	return s.url, nil
}

func (s *stubResourceFileService) SaveFile(
	context.Context, *multipart.FileHeader, uint64, string,
) (string, error) {
	return "", nil
}

func (s *stubResourceFileService) GetFile(context.Context, string) (io.ReadCloser, error) {
	return nil, nil
}

const testResourceHandle = "resource://xifDo7NTSL300Lp1goVutw"
