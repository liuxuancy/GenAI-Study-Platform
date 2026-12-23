package course

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"caveclass/internal/framework/access"
	"caveclass/internal/framework/testutil"
	"caveclass/internal/platform/cos"
	"caveclass/internal/platform/errs"
)

const signedURL = "https://bucket.example/object?q-signature=secret"

// memoryStorage 内存版对象存储。和真的一样：ctx 取消后任何操作都失败。
type memoryStorage struct {
	objects      map[string]int64
	contentTypes map[string]string
	putErr       error
	isTruncated  bool               // 存进去的比实际少一个字节
	afterPut     context.CancelFunc // 存完立刻取消请求，模拟用户关掉页面
	filename     string             // 最近一次签链接用的文件名
}

func newMemoryStorage() *memoryStorage {
	return &memoryStorage{objects: map[string]int64{}, contentTypes: map[string]string{}}
}

func (storage *memoryStorage) PutReader(ctx context.Context, objectKey, contentType string, reader io.Reader, contentLength int64) error {
	written, err := io.Copy(io.Discard, reader)
	if err != nil {
		return err
	}
	if storage.isTruncated {
		written--
	}
	storage.objects[objectKey] = written
	storage.contentTypes[objectKey] = contentType
	if storage.afterPut != nil {
		storage.afterPut()
	}
	return storage.putErr
}

func (storage *memoryStorage) Head(ctx context.Context, objectKey string) (int64, bool, error) {
	if ctx.Err() != nil {
		return 0, false, ctx.Err()
	}
	size, exists := storage.objects[objectKey]
	return size, exists, nil
}

func (storage *memoryStorage) Delete(ctx context.Context, objectKey string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	delete(storage.objects, objectKey)
	return nil
}

func (storage *memoryStorage) PresignedGetURL(_ context.Context, _, filename string, _ time.Duration) (string, error) {
	storage.filename = filename
	return signedURL, nil
}

func (storage *memoryStorage) PresignedInlineGetURL(ctx context.Context, objectKey, filename string, ttl time.Duration) (string, error) {
	return storage.PresignedGetURL(ctx, objectKey, filename, ttl)
}

func (storage *memoryStorage) PresignedPDFInlineGetURL(ctx context.Context, objectKey, filename string, ttl time.Duration) (string, error) {
	return storage.PresignedGetURL(ctx, objectKey, filename, ttl)
}

func (storage *memoryStorage) GetObjectHTTP(context.Context, string, string) (*cos.ObjectHTTPResponse, error) {
	return nil, errors.New("not implemented")
}

func (storage *memoryStorage) PresignedDocPreviewURL(ctx context.Context, objectKey string, ttl time.Duration) (string, error) {
	return storage.PresignedGetURL(ctx, objectKey, "", ttl)
}

var _ ObjectStorage = (*cos.Client)(nil)

func newUploadService(t *testing.T, storage ObjectStorage, limits cos.Limits) (*Service, *access.Principal, int64) {
	t.Helper()
	database := testutil.NewDB(t, Module{})
	if err := Seed(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	service := NewService(database)
	service.UseCOS(storage, limits)
	teacher := teacherPrincipal(t, database, "teacher1")
	created, err := service.CreateTeacherCourse(context.Background(), teacher, CreateCourseInput{Title: "Upload course"})
	if err != nil {
		t.Fatal(err)
	}
	return service, teacher, created.ID
}

var testLimits = cos.Limits{DocMaxBytes: 1 << 20, ArchiveMaxBytes: 2 << 20, PresignTTL: time.Minute}

func TestUploadStoresWholeFileAndRow(t *testing.T) {
	storage := newMemoryStorage()
	service, teacher, courseID := newUploadService(t, storage, testLimits)
	body := "%PDF-1.7\n" + strings.Repeat("x", 5000)
	item, err := service.UploadTeacherCourseResource(context.Background(), teacher, courseID, "第一章.PDF",
		int64(len(body)), strings.NewReader(body), UploadCourseResourceInput{})
	if err != nil {
		t.Fatal(err)
	}
	if item.MimeType != "application/pdf" || item.PublishStatus != PublishStatusDraft || len(storage.objects) != 1 {
		t.Fatalf("item = %+v objects = %v", item, storage.objects)
	}
	if err := service.DeleteTeacherCourseResource(context.Background(), teacher, courseID, item.ID); err != nil {
		t.Fatal(err)
	}
	if len(storage.objects) != 0 {
		t.Fatalf("object left after delete: %v", storage.objects)
	}
}

func TestFailedUploadLeavesNoObject(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(storage *memoryStorage, service *Service, cancel context.CancelFunc)
	}{
		{"put reports error", failPut},
		{"stored size differs", truncateObject},
		{"request canceled after put", cancelAfterPut},
		{"database insert fails", dropResourceTable},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			storage := newMemoryStorage()
			service, teacher, courseID := newUploadService(t, storage, testLimits)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			testCase.prepare(storage, service, cancel)
			_, err := service.UploadTeacherCourseResource(ctx, teacher, courseID, "a.pdf", 9,
				strings.NewReader("%PDF-1.7\n"), UploadCourseResourceInput{})
			if err == nil {
				t.Fatal("upload should fail")
			}
			if len(storage.contentTypes) != 1 || len(storage.objects) != 0 {
				t.Fatalf("puts = %d objects left = %v", len(storage.contentTypes), storage.objects)
			}
		})
	}
}

func failPut(storage *memoryStorage, _ *Service, _ context.CancelFunc) {
	storage.putErr = errors.New("response timeout")
}

func truncateObject(storage *memoryStorage, _ *Service, _ context.CancelFunc) {
	storage.isTruncated = true
}

func cancelAfterPut(storage *memoryStorage, _ *Service, cancel context.CancelFunc) {
	storage.afterPut = cancel
}

func dropResourceTable(_ *memoryStorage, service *Service, _ context.CancelFunc) {
	service.database.Exec("DROP TABLE course_resource")
}

func TestValidateResourceFileChecksContent(t *testing.T) {
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)
	if _, err := zipWriter.Create("word/document.xml"); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	zipHead := zipBuffer.String()
	oleHead := "\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1rest"
	pngHead := "\x89PNG\r\n\x1a\nrest"
	cases := []struct {
		filename string
		head     string
		mimeType string // 空表示应该被拒绝
	}{
		{"a.pdf", "%PDF-1.7", "application/pdf"},
		{"a.pdf", "MZ\x90\x00 fake exe", ""},
		{"a.pdf", "<html><script>alert(1)</script>", ""},
		{"a.png", pngHead, "image/png"},
		{"a.jpg", pngHead, "image/png"},
		{"a.png", "<html></html>", ""},
		{"a.webp", "RIFF\x00\x00\x00\x00WEBPVP8 ", "image/webp"},
		{"a.docx", zipHead, resourceFileTypes["docx"].mimeType},
		{"a.docx", oleHead, resourceFileTypes["docx"].mimeType}, // 加了密码的 docx
		{"a.doc", oleHead, "application/msword"},
		{"a.pptx", "%PDF-1.7", ""},
		{"a.zip", zipHead, "application/zip"},
		{"a.zip", oleHead, ""},
		{"a.rar", "Rar!\x1A\x07\x01\x00", "application/vnd.rar"},
		{"a.7z", "7z\xBC\xAF\x27\x1C\x00\x04", "application/x-7z-compressed"},
		{"a.md", "# 标题\n正文", "text/plain"},
		{"a.md", "<h1>标题</h1>", "text/plain"},
		{"a.txt", "\xB1\xEA\xCC\xE2 GBK", "text/plain"},
		{"a.txt", "MZ\x00\x01\x02", ""},
		{"a.html", "<html></html>", ""},
		{"noext", "%PDF-1.7", ""},
	}
	for _, testCase := range cases {
		_, mimeType, err := validateResourceFile(testCase.filename, 100, []byte(testCase.head), testLimits)
		if (err != nil) != (testCase.mimeType == "") || mimeType != testCase.mimeType {
			t.Errorf("%s %q: mimeType = %q err = %v, want %q", testCase.filename, testCase.head, mimeType, err, testCase.mimeType)
		}
	}
}

// 校验表里的扩展名必须都能生成对象路径，两处白名单不能走散。
func TestResourceFileTypesMatchObjectKeyWhitelist(t *testing.T) {
	for ext := range resourceFileTypes {
		if _, err := cos.OriginalObjectKey(1, "a."+ext); err != nil {
			t.Errorf("%s: %v", ext, err)
		}
	}
}

func TestSignedURLNotLoggedAndFileNameKeepsExtension(t *testing.T) {
	storage := newMemoryStorage()
	service, teacher, courseID := newUploadService(t, storage, testLimits)
	item, err := service.UploadTeacherCourseResource(context.Background(), teacher, courseID, "a.pdf", 8,
		strings.NewReader("%PDF-1.7"), UploadCourseResourceInput{DisplayName: "第一章讲义"})
	if err != nil {
		t.Fatal(err)
	}
	var logBuffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuffer, nil)))
	defer slog.SetDefault(previous)

	preview, err := service.GetCourseResourcePreview(context.Background(), teacher, courseID, item.ID)
	if err != nil || preview.URL != signedURL {
		t.Fatalf("preview = %+v err = %v", preview, err)
	}
	download, err := service.GetCourseResourceDownload(context.Background(), teacher, courseID, item.ID)
	if err != nil || download.URL != signedURL {
		t.Fatalf("download = %+v err = %v", download, err)
	}
	if download.FileName != "第一章讲义.pdf" || storage.filename != "第一章讲义.pdf" {
		t.Errorf("file name = %q signed = %q", download.FileName, storage.filename)
	}
	if !strings.Contains(logBuffer.String(), "GetCourseResourceDownload") {
		t.Fatalf("log not captured: %q", logBuffer.String())
	}
	if strings.Contains(logBuffer.String(), "q-signature") {
		t.Errorf("signed URL leaked into log: %s", logBuffer.String())
	}
}

// postUpload 走真实的 HTTP 服务。中间件和 AssignLogID 一样会换掉 Request。
func postUpload(t *testing.T, service *Service, principal *access.Principal, courseID int64, body io.Reader, contentType string) error {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.MaxMultipartMemory = 1 // 让文件一定落到临时目录
	var handlerErr error
	engine.POST("/courses/:id/resources", func(ctx *gin.Context) {
		ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), struct{}{}, "log id"))
		access.SetPrincipal(ctx, principal)
		_, handlerErr = NewHandler(service).UploadTeacherCourseResource(ctx)
		ctx.Status(http.StatusOK)
	})
	server := httptest.NewServer(engine)
	response, err := http.Post(server.URL+"/courses/"+strconv.FormatInt(courseID, 10)+"/resources", contentType, body)
	if err == nil {
		response.Body.Close()
	}
	server.Close() // 等处理结束再读 handlerErr
	return handlerErr
}

func newUploadForm(t *testing.T, filename string, content []byte) (io.Reader, string) {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &buffer, writer.FormDataContentType()
}

func TestUploadHandlerCleansTempFiles(t *testing.T) {
	storage := newMemoryStorage()
	service, teacher, courseID := newUploadService(t, storage, testLimits)
	tempDir := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, tempDir)
	}
	body, contentType := newUploadForm(t, "a.pdf", append([]byte("%PDF-1.7\n"), make([]byte, 500_000)...))
	if err := postUpload(t, service, teacher, courseID, body, contentType); err != nil {
		t.Fatal(err)
	}
	if len(storage.objects) != 1 {
		t.Fatalf("objects = %v", storage.objects)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("temp files left: %v", entries)
	}
}

func TestUploadHandlerRejectsHugeBody(t *testing.T) {
	storage := newMemoryStorage()
	service, teacher, courseID := newUploadService(t, storage, testLimits)
	body, contentType := newUploadForm(t, "a.zip", make([]byte, testLimits.GetMaxRequestBytes()+1))
	err := postUpload(t, service, teacher, courseID, body, contentType)
	if !errors.Is(err, errs.ErrBadRequest) || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("err = %v", err)
	}
}

// countingReader 记录被读走了多少字节。
type countingReader struct {
	reader io.Reader
	read   int
}

func (counter *countingReader) Read(buffer []byte) (int, error) {
	count, err := counter.reader.Read(buffer)
	counter.read += count
	return count, err
}

func TestUploadHandlerChecksOwnerBeforeReadingBody(t *testing.T) {
	storage := newMemoryStorage()
	service, _, courseID := newUploadService(t, storage, testLimits)
	other := teacherPrincipal(t, service.database, "teacher2")
	form, contentType := newUploadForm(t, "a.pdf", []byte("%PDF-1.7"))
	body := &countingReader{reader: form}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/", body)
	request.Header.Set("Content-Type", contentType)
	ctx.Request = request
	access.SetPrincipal(ctx, other)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(courseID, 10)}}
	_, err := NewHandler(service).UploadTeacherCourseResource(ctx)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	// 学生入口走同一套检查：老师用不了，别人的课也传不了
	if _, err := NewHandler(service).UploadStudentCourseResource(ctx); !errors.Is(err, errs.ErrForbidden) {
		t.Fatalf("teacher on student route: err = %v", err)
	}
	access.SetPrincipal(ctx, studentPrincipal(t, service.database, "student1"))
	if _, err := NewHandler(service).UploadStudentCourseResource(ctx); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("student on other's course: err = %v", err)
	}
	if body.read != 0 {
		t.Errorf("read %d bytes before permission check", body.read)
	}
}
