package phones

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
)

// The image reference is immutable for the whole read, including concurrent tag changes.
var imageReads phoneLocks
var fullDockerID = regexp.MustCompile("^[0-9a-f]{64}$")

func (s *Service) openImageReader(ctx context.Context, id string) (string, func(), error) {
	id = strings.TrimSpace(id)
	if !fullDockerID.MatchString(strings.TrimPrefix(id, "sha256:")) {
		return "", nil, fmt.Errorf("镜像摘要无效")
	}
	out, err := s.run.Run(ctx, "docker", "create", id, "/system/bin/sh")
	if err != nil {
		return "", nil, fmt.Errorf("建临时容器：%w", err)
	}
	cid := strings.TrimSpace(out)
	if !fullDockerID.MatchString(cid) {
		return "", nil, fmt.Errorf("未收到有效临时容器 ID")
	}
	return cid, func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, e := s.run.Run(cleanup, "docker", "rm", "-v", cid); e != nil {
			log.Printf("临时镜像读取容器清理失败 %s：%v", cid, e)
		}
	}, nil
}
