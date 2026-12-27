package main

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// 像素头像：把邮箱哈希成一个 5x5 左右对称的色块图案，输出 SVG。
// 不依赖任何第三方服务，也不泄露真实头像；暖色调取色。
var avatarPalette = []string{"#c65d3b", "#d98b3f", "#e0a458", "#8c5a3c", "#b3472f", "#a86f3e", "#d4683a"}

func identiconSVG(seed string, size int) string {
	h := sha256.Sum256([]byte(strings.ToLower(seed)))
	color := avatarPalette[int(h[0])%len(avatarPalette)]
	cell := size / 5
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#f6e7d3"/>`, size, size, size, size, size, size)
	bit := 0
	for y := 0; y < 5; y++ {
		for x := 0; x < 3; x++ {
			on := h[1+bit/8]&(1<<(bit%8)) != 0
			bit++
			if !on {
				continue
			}
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"/>`, x*cell, y*cell, cell, cell, color)
			if x < 2 { // 镜像到右侧
				fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"/>`, (4-x)*cell, y*cell, cell, cell, color)
			}
		}
	}
	b.WriteString("</svg>")
	return b.String()
}

// avatarSeed 是头像 URL 里的种子（邮箱哈希），不暴露邮箱本身。
func avatarSeed(email string) string { return hashHex(strings.ToLower(email), 16) }
