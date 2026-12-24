package studio

import "errors"

func (p *Process) FolderGrant(_ string) (string, error) {
	return "", errors.New("请使用服务器已经配置的来源目录")
}
