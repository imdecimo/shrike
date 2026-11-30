export function ensureBOM(text: string): string {
  return text.startsWith('\uFEFF') ? text : `\uFEFF${text}`
}

export function downloadText(filename: string, text: string) {
  const blob = new Blob([ensureBOM(text)], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = filename
  anchor.style.display = 'none'
  document.body.appendChild(anchor)
  try {
    anchor.click()
  } finally {
    anchor.remove()
    // 立即 revoke 会让部分浏览器取消尚未落盘的下载，推迟到当前任务之后再释放。
    setTimeout(() => URL.revokeObjectURL(url), 0)
  }
}
