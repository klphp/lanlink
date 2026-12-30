package main

import "embed"

// 前端构建产物嵌入二进制。
//
// 用 all: 前缀是为了把 public/ 里的点文件和子目录一起带上 ——
// 不加的话 frontend/dist 下的隐藏文件会被漏掉。
//
//go:embed all:frontend/dist
var assets embed.FS
