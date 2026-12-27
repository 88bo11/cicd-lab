package main

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// 5x5 点阵字体（每字 5 行，行宽 5，"/" 分隔）。用来把任意英文标题画成 ASCII 横幅。
var font5 = map[rune]string{
	'A': "  #  / # # /#   #/#####/#   #", 'B': "#### /#   #/#### /#   #/#### ",
	'C': " ####/#    /#    /#    / ####", 'D': "#### /#   #/#   #/#   #/#### ",
	'E': "#####/#    /#### /#    /#####", 'F': "#####/#    /#### /#    /#    ",
	'G': " ####/#    /#  ##/#   #/ ####", 'H': "#   #/#   #/#####/#   #/#   #",
	'I': "#####/  #  /  #  /  #  /#####", 'J': "  ###/   # /   # /#  # / ##  ",
	'K': "#   #/#  # /###  /#  # /#   #", 'L': "#    /#    /#    /#    /#####",
	'M': "#   #/## ##/# # #/#   #/#   #", 'N': "#   #/##  #/# # #/#  ##/#   #",
	'O': " ### /#   #/#   #/#   #/ ### ", 'P': "#### /#   #/#### /#    /#    ",
	'Q': " ### /#   #/#   #/# # #/ ## #", 'R': "#### /#   #/#### /#  # /#   #",
	'S': " ####/#    / ### /    #/#### ", 'T': "#####/  #  /  #  /  #  /  #  ",
	'U': "#   #/#   #/#   #/#   #/ ### ", 'V': "#   #/#   #/#   #/ # # /  #  ",
	'W': "#   #/#   #/# # #/## ##/#   #", 'X': "#   #/ # # /  #  / # # /#   #",
	'Y': "#   #/ # # /  #  /  #  /  #  ", 'Z': "#####/   # /  #  / #   /#####",
	'0': " ### /#   #/#  ##/#   #/ ### ", '1': "  #  / ##  /  #  /  #  /#####",
	'2': " ### /#   #/   # / #   /#####", '3': "#### /    #/  ## /    #/#### ",
	'4': "   # /  ## / # # /#####/   # ", '5': "#####/#    /#### /    #/#### ",
	'6': " ### /#    /#### /#   #/ ### ", '7': "#####/    #/   # /  #  /  #  ",
	'8': " ### /#   #/ ### /#   #/ ### ", '9': " ### /#   #/ ####/    #/ ### ",
	' ': "     /     /     /     /     ", '.': "     /     /     /     /  ## ",
	'-': "     /     / ####/     /     ", '_': "     /     /     /     /#####",
	':': "     / ##  /     / ##  /     ", '/': "    #/   # /  #  / #   /#    ",
	'!': "  #  /  #  /  #  /     /  #  ", '?': " ### /#   #/   # /     /  #  ",
	'@': " ### /#   #/# ###/#    / ### ", '#': " # # /#####/ # # /#####/ # # ",
	'&': " ##  /#  # / ##  /#  # / ## #", '+': "     /  #  /#####/  #  /     ",
}

// ASCIIBanner 把文本画成 5 行 ASCII 横幅。不认识的字符按空格处理。
func ASCIIBanner(s string) string {
	s = strings.ToUpper(s)
	if len(s) > 16 {
		s = s[:16]
	}
	var rows [5]strings.Builder
	for i, r := range s {
		g, ok := font5[r]
		if !ok {
			g = font5[' ']
		}
		parts := strings.Split(g, "/")
		for j := 0; j < 5; j++ {
			if i > 0 {
				rows[j].WriteString("  ")
			}
			rows[j].WriteString(parts[j])
		}
	}
	var out strings.Builder
	for j := 0; j < 5; j++ {
		out.WriteString(rows[j].String())
		out.WriteByte('\n')
	}
	return strings.TrimRight(out.String(), "\n")
}

// frameTitle 画一个终端风格的标题条：┌─ 标题 ─────┐
func frameTitle(title string, width int) [3]string {
	title = " " + title + " "
	runes := []rune(title)
	n := width - 2 - len(runes) // 两边 ┌┐ + 标题
	if n < 2 {
		n = 2
	}
	return [3]string{
		"┌" + title + strings.Repeat("─", n) + "┐",
		"",
		"└" + strings.Repeat("─", width-2) + "┘",
	}
}

// label 画 [ label ] 这种小标签（终端提示符风格）
func label(s string) string { return "[ " + s + " ]" }

// hashHex 取任意字符串的 sha256 前 n 位（做头像 / 匿名 id）
func hashHex(s string, n int) string {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
	return sum[:n]
}

// DefaultASCII 是 hero 区默认的装饰图（配置 owner.ascii_art 可覆盖）。
const DefaultASCII = `          ( (
           ) )
         ........
         |      |]
         \      /
          '-----'`
