/**
 * MessageInput 消息输入组件：文本输入（Enter 发送 / Shift+Enter 换行）+ 图片/文件上传。
 * 上传入口有三种：工具栏按钮选择、拖拽文件到输入区、粘贴剪贴板图片。
 * 上传走 uploadService，成功后按返回的 kind 交给上层：图片 → onSendImage，其他 → onSendFile。
 */
import { createEl } from '../utils/dom.js';
import { uploadService, MAX_UPLOAD_SIZE } from '../services/uploadService.js';
import { toast } from './Toast.js';

/** 「文件」按钮可选类型（与后端 allowedExts 白名单对齐的主要类型，选不到的类型前端不展示） */
const FILE_ACCEPT = [
  '.pdf', '.doc', '.docx', '.xls', '.xlsx', '.ppt', '.pptx',
  '.txt', '.md', '.csv', '.json', '.log', '.epub', '.odt', '.ods', '.odp',
  '.zip', '.rar', '.7z', '.tar', '.gz',
  '.mp3', '.wav', '.aac', '.m4a', '.ogg', '.flac',
  '.mp4', '.mov', '.webm', '.mkv', '.avi',
].join(',');

/**
 * @param {object} options
 * @param {Function} options.onSendText (text) => void|Promise
 * @param {Function} options.onSendImage ({ url, name, size }) => void|Promise
 * @param {Function} options.onSendFile ({ url, name, size }) => void|Promise
 */
export function createMessageInput({ onSendText, onSendImage, onSendFile } = {}) {
  const el = createEl('div', 'message-input');

  // 上传/发送进度提示（仅上传期间显示）
  const hint = createEl('div', 'msg-upload-hint', el);
  hint.style.display = 'none';

  const textarea = document.createElement('textarea');
  textarea.className = 'msg-textarea';
  textarea.placeholder = '输入消息，Enter 发送，Shift+Enter 换行；可拖拽文件到此处上传';
  el.appendChild(textarea);

  const toolbar = createEl('div', 'msg-toolbar', el);

  // ---------- 图片上传（隐藏原生 file input） ----------
  const imageInput = document.createElement('input');
  imageInput.type = 'file';
  imageInput.accept = 'image/*';
  imageInput.multiple = true;
  imageInput.style.display = 'none';
  imageInput.addEventListener('change', () => {
    const files = Array.from(imageInput.files || []);
    imageInput.value = '';
    handleFiles(files);
  });
  toolbar.appendChild(imageInput);

  // ---------- 任意文件上传 ----------
  const fileInput = document.createElement('input');
  fileInput.type = 'file';
  fileInput.accept = FILE_ACCEPT;
  fileInput.multiple = true;
  fileInput.style.display = 'none';
  fileInput.addEventListener('change', () => {
    const files = Array.from(fileInput.files || []);
    fileInput.value = '';
    handleFiles(files);
  });
  toolbar.appendChild(fileInput);

  const imageBtn = createEl('button', 'btn btn-sm btn-ghost', toolbar);
  imageBtn.type = 'button';
  imageBtn.textContent = '图片';
  imageBtn.addEventListener('click', () => imageInput.click());

  const fileBtn = createEl('button', 'btn btn-sm btn-ghost', toolbar);
  fileBtn.type = 'button';
  fileBtn.textContent = '文件';
  fileBtn.title = `上传文件（单个不超过 ${MAX_UPLOAD_SIZE / 1024 / 1024}MB）`;
  fileBtn.addEventListener('click', () => fileInput.click());

  const sendBtn = createEl('button', 'btn btn-sm btn-primary', toolbar);
  sendBtn.type = 'button';
  sendBtn.textContent = '发送';
  sendBtn.addEventListener('click', submit);

  textarea.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      submit();
    }
  });

  // ---------- 粘贴剪贴板上传（截图直接发） ----------
  textarea.addEventListener('paste', (e) => {
    const items = (e.clipboardData && e.clipboardData.files) || [];
    const images = Array.from(items).filter((f) => f.type && f.type.startsWith('image/'));
    if (!images.length) return; // 纯文本粘贴交回浏览器默认行为
    e.preventDefault();
    handleFiles(images);
  });

  // ---------- 拖拽上传 ----------
  ['dragenter', 'dragover'].forEach((evt) =>
    el.addEventListener(evt, (e) => {
      e.preventDefault();
      el.classList.add('dragging');
    }),
  );
  ['dragleave', 'drop'].forEach((evt) =>
    el.addEventListener(evt, (e) => {
      e.preventDefault();
      // dragleave 会在子元素之间反复触发，只有真正离开输入区才取消高亮
      if (evt === 'dragleave' && el.contains(e.relatedTarget)) return;
      el.classList.remove('dragging');
    }),
  );
  el.addEventListener('drop', (e) => {
    const files = Array.from((e.dataTransfer && e.dataTransfer.files) || []);
    if (files.length) handleFiles(files);
  });

  /** 正在进行的上传数量（并发上传时只有全部结束才恢复按钮） */
  let uploading = 0;

  function beginUpload(text) {
    uploading += 1;
    hint.style.display = '';
    hint.textContent = text;
    fileBtn.disabled = true;
    imageBtn.disabled = true;
  }

  function endUpload() {
    uploading = Math.max(0, uploading - 1);
    if (uploading === 0) {
      hint.style.display = 'none';
      hint.textContent = '';
      // 若正在发送文本则保持发送按钮禁用
      fileBtn.disabled = false;
      imageBtn.disabled = false;
    }
  }

  /** 逐个上传：单个失败不影响其余文件 */
  async function handleFiles(files) {
    const list = (files || []).filter(Boolean);
    if (!list.length) return;

    for (const file of list) {
      if (file.size > MAX_UPLOAD_SIZE) {
        toast.show(`「${file.name}」超过 ${MAX_UPLOAD_SIZE / 1024 / 1024}MB，已跳过`, 'error');
        continue;
      }
      beginUpload(`正在上传「${file.name}」…`);
      try {
        const meta = await uploadService.uploadFile(file);
        if (meta.kind === 'image' && onSendImage) {
          await onSendImage(meta);
        } else if (onSendFile) {
          await onSendFile(meta);
        }
      } catch (err) {
        toast.show(err.message || `「${file.name}」上传失败`, 'error');
      } finally {
        endUpload();
      }
    }
  }

  /** 提交文本消息 */
  function submit() {
    const text = textarea.value.trim();
    if (!text) return;
    onSendText && onSendText(text);
    textarea.value = '';
    textarea.focus();
  }

  /** 发送中禁用（防止连点） */
  function setSending(sending) {
    sendBtn.disabled = sending;
    sendBtn.textContent = sending ? '发送中…' : '发送';
  }

  return { el, setSending, focus: () => textarea.focus() };
}
