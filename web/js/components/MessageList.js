/**
 * MessageList 消息列表组件：渲染当前会话消息（气泡式），自动滚动到底部。
 * 消息类型：text 文本 / image 图片预览 / file 文件卡片（点击下载）。
 * 订阅 store.messages / user / roomMembers：新消息、自身资料变化、成员头像变化时自动重渲染。
 */
import { createEl, escapeHtml } from '../utils/dom.js';
import { getState, subscribe } from '../store/index.js';
import { formatSize, formatTime } from '../utils/format.js';
import { createAvatar } from './Avatar.js';
import { resolveAssetUrl } from '../config/env.js';
import { uploadService } from '../services/uploadService.js';
import { toast } from './Toast.js';

/** 文件扩展名 → 图标，让文件卡片一眼可辨类型 */
const FILE_ICONS = {
  pdf: '📕',
  doc: '📘', docx: '📘', odt: '📘',
  xls: '📗', xlsx: '📗', csv: '📗', ods: '📗',
  ppt: '📙', pptx: '📙', odp: '📙',
  zip: '🗜️', rar: '🗜️', '7z': '🗜️', tar: '🗜️', gz: '🗜️',
  txt: '📄', md: '📄', json: '📄', log: '📄', epub: '📖',
  mp3: '🎵', wav: '🎵', aac: '🎵', m4a: '🎵', ogg: '🎵', flac: '🎵',
  mp4: '🎬', mov: '🎬', webm: '🎬', mkv: '🎬', avi: '🎬',
};

/** 取附件展示名：优先消息里的原始文件名，历史消息回退到 URL 末段并解码 */
function fileDisplayName(msg) {
  if (msg.file_name) return msg.file_name;
  const last = String(msg.content || '').split('/').pop() || '附件';
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

function fileIcon(name) {
  const ext = String(name || '').split('.').pop().toLowerCase();
  return FILE_ICONS[ext] || '📎';
}

export function createMessageList() {
  const el = createEl('div', 'message-list');

  /**
   * 由 sender_id 解析发送者展示信息（昵称 + 头像）。
   * 头像优先级：自己的资料 user.avatar → 私聊对象 activeUser.avatar → 群成员 member.user.avatar。
   */
  function senderInfo(senderId) {
    const { user, activeUser, roomMembers } = getState();
    if (senderId === user?.id) return { name: '', avatar: user?.avatar || '' };
    if (activeUser && senderId === activeUser.id) {
      return { name: activeUser.nickname || '对方', avatar: activeUser.avatar || '' };
    }
    // 成员接口返回 { user_id, role, user: { nickname, avatar } }，昵称与头像在 user 关联对象上
    const member = roomMembers.find((m) => m.user_id === senderId);
    if (member) return { name: member.user?.nickname || `用户${senderId}`, avatar: member.user?.avatar || '' };
    return { name: `用户${senderId}`, avatar: '' };
  }

  /** 渲染文件卡片（按钮语义：点击触发鉴权下载） */
  function renderFileCard(msg) {
    const name = fileDisplayName(msg);
    const sizeText = msg.file_size ? formatSize(msg.file_size) : '点击下载';
    return `
      <button type="button" class="msg-file-card" data-download-id="${escapeHtml(msg.id)}" title="下载 ${escapeHtml(name)}">
        <span class="msg-file-icon">${fileIcon(name)}</span>
        <span class="msg-file-info">
          <span class="msg-file-name">${escapeHtml(name)}</span>
          <span class="msg-file-size">${escapeHtml(sizeText)}</span>
        </span>
        <span class="msg-file-action">下载</span>
      </button>`;
  }

  /** 渲染单条消息内容（按 type 区分展示） */
  function renderContent(msg) {
    if (msg.type === 'image') {
      return `<a class="msg-image-link" href="${escapeHtml(resolveAssetUrl(msg.content))}" target="_blank" rel="noopener">
        <img class="msg-image" src="${escapeHtml(resolveAssetUrl(msg.content))}" alt="图片消息" loading="lazy">
      </a>`;
    }
    if (msg.type === 'file') return renderFileCard(msg);
    return `<span class="msg-text">${escapeHtml(msg.content)}</span>`;
  }

  /** 点击文件卡片：带 JWT 下载，响应头里的原始文件名即为保存名 */
  async function downloadAttachment(msg, btn) {
    const action = btn.querySelector('.msg-file-action');
    const originText = action ? action.textContent : '';
    if (action) action.textContent = '下载中…';
    btn.disabled = true;
    try {
      await uploadService.downloadMessage(msg);
    } catch (err) {
      toast.show(err.message || '附件下载失败', 'error');
    } finally {
      if (action) action.textContent = originText || '下载';
      btn.disabled = false;
    }
  }

  function render() {
    const { messages, user } = getState();
    el.innerHTML = '';
    if (!messages.length) {
      const tip = createEl('div', 'empty-tip', el);
      tip.textContent = '还没有消息，说点什么吧';
      return;
    }
    messages.forEach((msg) => {
      const isSelf = user && msg.sender_id === user.id;
      const row = createEl('div', `msg-row ${isSelf ? 'msg-self' : 'msg-other'}`, el);
      const { name, avatar } = senderInfo(msg.sender_id);
      row.appendChild(createAvatar({ id: msg.sender_id, nickname: name || '我', avatar }, 36));
      const body = createEl('div', 'msg-body', row);
      if (name) body.innerHTML += `<div class="msg-sender">${escapeHtml(name)}</div>`;
      const bubble = createEl('div', 'msg-bubble', body);
      bubble.innerHTML = renderContent(msg);

      // 文件卡片需要绑定下载行为（innerHTML 不会保留事件监听）
      const fileCard = bubble.querySelector('[data-download-id]');
      if (fileCard) {
        fileCard.addEventListener('click', () => downloadAttachment(msg, fileCard));
      }

      const meta = createEl('div', 'msg-meta', body);
      meta.textContent = formatTime(msg.created_at);
    });
    scrollToBottom();
  }

  function scrollToBottom() {
    el.scrollTop = el.scrollHeight;
  }

  // 消息、自身资料、成员头像任一变化都重渲染
  const unsubs = [
    subscribe('messages', render),
    subscribe('user', render),
    subscribe('roomMembers', render),
  ];
  render();

  return { el, scrollToBottom, destroy: () => unsubs.forEach((u) => u()) };
}
