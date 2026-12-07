/**
 * 文件上传/下载业务服务：
 *   - uploadFile：上传并返回可直接展示的 URL + 原始文件名/大小/类型（图片或文件）
 *   - upload：兼容旧调用，只返回 URL（头像等场景）
 *   - downloadMessage：按消息下载附件，还原聊天里展示的原始文件名
 */
import { uploadApi } from '../api/upload.js';
import { resolveAssetUrl } from '../config/env.js';
import { saveBlob } from '../utils/download.js';

/** 单文件大小上限，与后端 config.yaml 的 upload.max_size（10485760）保持一致 */
export const MAX_UPLOAD_SIZE = 10 * 1024 * 1024;

/** 可作为图片消息直接预览的类型判定（后端也会返回 kind，这里用于兜底） */
function isImageFile(file) {
  return !!(file && file.type && file.type.startsWith('image/'));
}

/**
 * 上传文件并返回元信息。
 * @param {File} file 浏览器文件对象
 * @returns {Promise<{url: string, name: string, size: number, kind: 'image'|'file'}>}
 */
export async function uploadFile(file) {
  if (!file) throw new Error('未选择文件');
  if (file.size > MAX_UPLOAD_SIZE) {
    throw new Error(`文件大小超过限制（最大 ${MAX_UPLOAD_SIZE / 1024 / 1024}MB）`);
  }

  const res = await uploadApi.upload(file);
  const data = (res && res.data) || {};
  return {
    // url：完整可访问地址（图片预览/头像展示用）
    url: resolveAssetUrl(data.url || ''),
    // path：服务器返回的相对路径（写入消息 content，避免把部署域名一起落库）
    path: data.url || '',
    name: data.name || file.name,
    size: typeof data.size === 'number' ? data.size : file.size,
    kind: data.kind === 'image' || isImageFile(file) ? 'image' : 'file',
  };
}

/**
 * 下载消息附件并触发浏览器保存。
 * @param {object} message 消息对象（需含 id，file_name 可选）
 */
export async function downloadMessage(message) {
  if (!message) throw new Error('消息不存在');
  if (!message.id) throw new Error('消息缺少 ID，无法下载');

  const { blob, filename } = await uploadApi.downloadFile(message.id);
  saveBlob(blob, message.file_name || filename || 'download');
}

export const uploadService = {
  /** 上传并返回元信息（图片/文件消息使用） */
  uploadFile,

  /** 上传并只返回完整 URL（头像等只需 URL 的场景） */
  async upload(file) {
    const meta = await uploadFile(file);
    return meta.url;
  },

  /** 下载消息附件 */
  downloadMessage,
};
