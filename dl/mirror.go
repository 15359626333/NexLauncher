package dl

import "strings"

// markMirrorDead 记录镜像不可用的结论，后续请求直接走官方地址。
func (c *Client) markMirrorDead(u string) {
	if !strings.HasPrefix(u, mirrorBase) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	dead := false
	c.mirrorOK = &dead
}
