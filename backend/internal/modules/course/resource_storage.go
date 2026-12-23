// 课程资料用到的对象存储：接口定义，以及"没人引用的文件"的清理。

package course

import (
	"context"
	"io"
	"time"

	"github.com/liuxuancy/Libs/logs"

	"caveclass/internal/platform/cos"
)

// objectCleanupTimeout 清理一个对象最多等多久。
const objectCleanupTimeout = 10 * time.Second

// ObjectStorage 课程资料需要的对象存储能力，由 cos.Client 实现；测试里换成内存版。
type ObjectStorage interface {
	PutReader(ctx context.Context, objectKey, contentType string, reader io.Reader, contentLength int64) error
	Head(ctx context.Context, objectKey string) (size int64, exists bool, err error)
	Delete(ctx context.Context, objectKey string) error
	PresignedGetURL(ctx context.Context, objectKey, filename string, ttl time.Duration) (string, error)
	PresignedInlineGetURL(ctx context.Context, objectKey, filename string, ttl time.Duration) (string, error)
	PresignedPDFInlineGetURL(ctx context.Context, objectKey, filename string, ttl time.Duration) (string, error)
	PresignedDocPreviewURL(ctx context.Context, objectKey string, ttl time.Duration) (string, error)
	GetObjectHTTP(ctx context.Context, objectKey, rangeHeader string) (*cos.ObjectHTTPResponse, error)
}

// deleteUnreferencedObject 删掉数据库里已经没有记录指向的文件。
// 失败只记警告：留下的文件用户看不到，按日志里的 object_key 手动清理即可。
func deleteUnreferencedObject(ctx context.Context, storage ObjectStorage, objectKey string) {
	// 用户关掉页面会取消请求的 ctx，清理不能跟着一起取消；日志 ID 等信息仍然保留
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), objectCleanupTimeout)
	defer cancel()
	if err := storage.Delete(cleanupCtx, objectKey); err != nil {
		logs.CtxWarn(cleanupCtx, "[deleteUnreferencedObject] object left in storage: object_key=%s err=%v", objectKey, err)
	}
}
