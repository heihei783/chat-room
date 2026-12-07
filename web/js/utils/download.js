/**
 * 下载工具：从响应头解析文件名、把 Blob 触发为浏览器保存动作。
 * 与业务无关，仅供下载链路复用。
 */

/**
 * 解析 Content-Disposition 中的文件名。
 * 兼容两种写法：
 *   - RFC 5987：filename*=UTF-8''%E6%96%87%E4%BB%B6.pdf（中文文件名走这条）
 *   - 传统写法：filename="file.pdf"
 * @param {string|null} header 响应头原始值
 * @returns {string} 解析不到时返回空字符串
 */
export function parseContentDispositionFilename(header) {
  if (!header) return '';

  // 1. 优先取 filename*（带字符集声明，服务端对中文文件名使用此形式）
  const extMatch = /filename\*=\s*([^;]+)/i.exec(header);
  if (extMatch) {
    let value = extMatch[1].trim().replace(/^["']|["']$/g, '');
    const parts = value.split("''");
    if (parts.length === 2) {
      const charset = (parts[0] || 'utf-8').toLowerCase();
      try {
        return charset === 'utf-8' ? decodeURIComponent(parts[1]) : parts[1];
      } catch {
        return parts[1];
      }
    }
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  }

  // 2. 回退到普通 filename
  const plainMatch = /filename=\s*["']?([^"';]+)["']?/i.exec(header);
  return plainMatch ? plainMatch[1].trim() : '';
}

/**
 * 触发浏览器下载：Blob → objectURL → 临时 <a download>。
 * @param {Blob} blob 文件内容
 * @param {string} filename 保存时使用的文件名
 */
export function saveBlob(blob, filename) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename || 'download';
  a.rel = 'noopener';
  document.body.appendChild(a);
  a.click();
  a.remove();
  // 稍后释放，避免部分浏览器下载未开始就被回收
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
