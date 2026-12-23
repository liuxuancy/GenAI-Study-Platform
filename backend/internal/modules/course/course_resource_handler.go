package course

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/liuxuancy/Libs/logs"

	"caveclass/internal/framework/access"
	"caveclass/internal/platform/errs"
	"caveclass/internal/platform/resp"
)

// ListTeacherCourseResources GET /api/teacher/courses/:id/resources
func (handler *Handler) ListTeacherCourseResources(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := resp.GetInt64PathParam(ctx, "id")
	if err != nil {
		return nil, err
	}
	return handler.service.ListTeacherCourseResources(ctx.Request.Context(), principal, courseID,
		ctx.Query("publish"), ctx.Query("type"), ctx.Query("chapterKey"), ctx.Query("search"))
}

// UploadTeacherCourseResource POST /api/teacher/courses/:id/resources
func (handler *Handler) UploadTeacherCourseResource(ctx *gin.Context) (any, error) {
	return handler.uploadCourseResource(ctx, false)
}

// UploadStudentCourseResource POST /api/student/courses/:id/resources
func (handler *Handler) UploadStudentCourseResource(ctx *gin.Context) (any, error) {
	return handler.uploadCourseResource(ctx, true)
}

func (handler *Handler) uploadCourseResource(ctx *gin.Context, student bool) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := resp.GetInt64PathParam(ctx, "id")
	if err != nil {
		return nil, err
	}
	// 先查权限再收文件，并在读之前限住请求体，免得白收几百 MB
	maxRequestBytes, err := handler.service.GetResourceUploadLimit(ctx.Request.Context(), principal, courseID, student)
	if err != nil {
		return nil, err
	}
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxRequestBytes)
	fileHeader, err := ctx.FormFile("file")
	if ctx.Request.MultipartForm != nil {
		// 大文件会落到临时目录。日志中间件换过 Request，标准库清理的是旧的那个，所以这里自己删
		defer ctx.Request.MultipartForm.RemoveAll()
	}
	if err != nil {
		if _, isTooLarge := errors.AsType[*http.MaxBytesError](err); isTooLarge {
			return nil, errs.BadRequest("file exceeds size limit")
		}
		return nil, errs.BadRequest("file is required")
	}
	file, err := fileHeader.Open()
	if err != nil {
		return nil, errs.BadRequest("failed to read upload")
	}
	defer file.Close()
	input := UploadCourseResourceInput{
		ScopeType:   ctx.PostForm("scopeType"),
		ChapterKey:  ctx.PostForm("chapterKey"),
		SectionKey:  ctx.PostForm("sectionKey"),
		DisplayName: ctx.PostForm("displayName"),
	}
	if student {
		return handler.service.UploadStudentCourseResource(ctx.Request.Context(), principal, courseID,
			fileHeader.Filename, fileHeader.Size, file, input)
	}
	return handler.service.UploadTeacherCourseResource(ctx.Request.Context(), principal, courseID,
		fileHeader.Filename, fileHeader.Size, file, input)
}

// PatchTeacherCourseResource PATCH /api/teacher/courses/:id/resources/:resourceId
func (handler *Handler) PatchTeacherCourseResource(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := resp.GetInt64PathParam(ctx, "id")
	if err != nil {
		return nil, err
	}
	resourceID, err := resp.GetInt64PathParam(ctx, "resourceId")
	if err != nil {
		return nil, err
	}
	var body PatchCourseResourceInput
	if err := resp.BindJSON(ctx, &body); err != nil {
		return nil, err
	}
	return handler.service.PatchTeacherCourseResource(ctx.Request.Context(), principal, courseID, resourceID, body)
}

// PublishTeacherCourseResource PATCH /api/teacher/courses/:id/resources/:resourceId/publish
func (handler *Handler) PublishTeacherCourseResource(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := resp.GetInt64PathParam(ctx, "id")
	if err != nil {
		return nil, err
	}
	resourceID, err := resp.GetInt64PathParam(ctx, "resourceId")
	if err != nil {
		return nil, err
	}
	var body PublishCourseResourceInput
	if err := resp.BindJSON(ctx, &body); err != nil {
		return nil, err
	}
	return handler.service.PublishTeacherCourseResource(ctx.Request.Context(), principal, courseID, resourceID, body)
}

// DeleteTeacherCourseResource DELETE /api/teacher/courses/:id/resources/:resourceId
func (handler *Handler) DeleteTeacherCourseResource(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := resp.GetInt64PathParam(ctx, "id")
	if err != nil {
		return nil, err
	}
	resourceID, err := resp.GetInt64PathParam(ctx, "resourceId")
	if err != nil {
		return nil, err
	}
	if err := handler.service.DeleteTeacherCourseResource(ctx.Request.Context(), principal, courseID, resourceID); err != nil {
		return nil, err
	}
	return gin.H{"ok": true}, nil
}

// ListStudentCourseResources GET /api/student/courses/:id/resources
func (handler *Handler) ListStudentCourseResources(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := resp.GetInt64PathParam(ctx, "id")
	if err != nil {
		return nil, err
	}
	return handler.service.ListStudentCourseResources(ctx.Request.Context(), principal, courseID,
		ctx.Query("type"), ctx.Query("chapterKey"), ctx.Query("search"))
}

// GetCourseResourcePreview GET /api/courses/:courseId/resources/:resourceId/preview
func (handler *Handler) GetCourseResourcePreview(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := courseResourcePathCourseID(ctx)
	if err != nil {
		return nil, err
	}
	resourceID, err := resp.GetInt64PathParam(ctx, "resourceId")
	if err != nil {
		return nil, err
	}
	return handler.service.GetCourseResourcePreview(ctx.Request.Context(), principal, courseID, resourceID)
}

// ServeCourseResourcePreviewStream GET /api/courses/:courseId/resources/:resourceId/preview/stream
func (handler *Handler) ServeCourseResourcePreviewStream(ctx *gin.Context) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	courseID, err := courseResourcePathCourseID(ctx)
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	resourceID, err := resp.GetInt64PathParam(ctx, "resourceId")
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	obj, err := handler.service.StreamCourseResourcePDFPreview(
		ctx.Request.Context(), principal, courseID, resourceID, ctx.GetHeader("Range"),
	)
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	defer obj.Body.Close()
	writeCOSStreamHeaders(ctx, obj.Header)
	ctx.Status(obj.StatusCode)
	if _, err := io.Copy(ctx.Writer, obj.Body); err != nil {
		logs.CtxWarn(ctx.Request.Context(), "[ServeCourseResourcePreviewStream] stream interrupted: %v", err)
	}
}

func writeCOSStreamHeaders(ctx *gin.Context, src http.Header) {
	if src == nil {
		return
	}
	for _, key := range []string{
		"Content-Type",
		"Content-Length",
		"Content-Range",
		"Accept-Ranges",
		"ETag",
		"Cache-Control",
	} {
		if value := src.Get(key); value != "" {
			ctx.Header(key, value)
		}
	}
	if src.Get("Content-Type") == "" {
		ctx.Header("Content-Type", "application/pdf")
	}
	ctx.Header("Content-Disposition", "inline")
}

// GetCourseResourceDownload GET /api/courses/:courseId/resources/:resourceId/download
func (handler *Handler) GetCourseResourceDownload(ctx *gin.Context) (any, error) {
	principal, err := access.GetCurrentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	courseID, err := courseResourcePathCourseID(ctx)
	if err != nil {
		return nil, err
	}
	resourceID, err := resp.GetInt64PathParam(ctx, "resourceId")
	if err != nil {
		return nil, err
	}
	result, err := handler.service.GetCourseResourceDownload(ctx.Request.Context(), principal, courseID, resourceID)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(ctx.Query("redirect"), "1") || strings.EqualFold(ctx.Query("redirect"), "true") {
		ctx.Redirect(302, result.URL)
		return nil, nil
	}
	return result, nil
}

func courseResourcePathCourseID(ctx *gin.Context) (int64, error) {
	if raw := strings.TrimSpace(ctx.Param("courseId")); raw != "" {
		return strconv.ParseInt(raw, 10, 64)
	}
	return resp.GetInt64PathParam(ctx, "id")
}
