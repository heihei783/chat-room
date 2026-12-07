/**
 * 文件上传接口（需 JWT）：上传返回可访问 URL 与元信息，下载按消息 ID 走鉴权接口。
 */
import { http } from './http.js';

export const uploadApi = {
  /** 上传文件（multipart），返回 { url, name, size, kind } */
  upload: (file) => http.upload('/api/upload', file),

  /** 下载消息附件（鉴权 + 还原原始文件名），返回 { blob, filename } */
  downloadFile: (messageId) => http.download(`/api/messages/${messageId}/download`),
};
