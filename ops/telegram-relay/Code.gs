// Deploy as its own Apps Script web app. Bot and signing credentials are script properties.
const RELAY_WINDOW = 90;
const RELAY_METHODS = ['probe', 'getMe', 'sendPoll', 'sendMessage', 'draftResetDM', 'draftReadyDM', 'verifyPrivateChat', 'privateChatReady'];

function doGet() {
  return relayResponse_({ok: false, code: 'post_required'});
}

function doPost(event) {
  try {
    return relayResponse_(dispatchRelay_(event && event.postData && event.postData.contents));
  } catch (_) {
    return relayResponse_({ok: false, code: 'relay_unavailable'});
  }
}

function dispatchRelay_(body) {
  const failure = code => ({ok: false, code});
  if (typeof body !== 'string' || body.length > 8192) return failure('invalid_request');

  let request;
  try { request = JSON.parse(body); } catch (_) { return failure('invalid_request'); }
  if (!request || request.v !== 1 || !Number.isSafeInteger(request.time) ||
      !RELAY_METHODS.includes(request.action) ||
      typeof request.nonce !== 'string' || !/^[A-Za-z0-9_-]{22}$/.test(request.nonce) ||
      typeof request.payload !== 'string' || !/^[A-Za-z0-9_-]{1,6000}$/.test(request.payload) ||
      typeof request.signature !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(request.signature)) {
    return failure('invalid_request');
  }

  const now = Math.floor(Date.now() / 1000);
  const properties = PropertiesService.getScriptProperties();
  const secret = properties.getProperty('AOE4_RELAY_SECRET') || '';
  if (!/^[A-Za-z0-9_-]{43,128}$/.test(secret) || Math.abs(now - request.time) > RELAY_WINDOW) {
    return failure('unauthorized');
  }
  const encoded = [request.v, request.time, request.nonce, request.action, request.payload].join('\n');
  const expected = Utilities.base64EncodeWebSafe(
    Utilities.computeHmacSha256Signature(encoded, secret, Utilities.Charset.UTF_8)
  ).replace(/=+$/, '');
  if (!equalSignature_(request.signature, expected)) return failure('unauthorized');

  let payload;
  try {
    const padded = request.payload + '='.repeat((4 - request.payload.length % 4) % 4);
    payload = JSON.parse(Utilities.newBlob(Utilities.base64DecodeWebSafe(padded)).getDataAsString('UTF-8'));
  } catch (_) {
    return failure('invalid_request');
  }
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return failure('invalid_request');

  const reserved = reserveNonce_(properties, request.nonce, request.time, now);
  if (reserved) return failure(reserved);

  if (request.action === 'probe') {
    try {
      const probe = UrlFetchApp.fetch('https://api.telegram.org/', {
        followRedirects: false, muteHttpExceptions: true, validateHttpsCertificates: true
      });
      return {ok: true, telegramReachable: probe.getResponseCode() < 500};
    } catch (_) { return failure('telegram_unreachable'); }
  }

  const token = properties.getProperty('AOE4_TELEGRAM_BOT_TOKEN') || '';
  const chat = properties.getProperty('AOE4_TELEGRAM_CHAT_ID') || '';
  if (!/^\d{5,20}:[A-Za-z0-9_-]{20,128}$/.test(token)) return failure('bot_not_configured');

  const group = properties.getProperty('AOE4_TELEGRAM_GROUP_ID') || chat;
  if (request.action === 'privateChatReady') return {ok:true, groupReady: !!resolveResetGroup_(token, group)};
  let method = request.action;
  let telegramBody = {};
  if (method === 'draftResetDM' || method === 'draftReadyDM' || method === 'verifyPrivateChat') {
    const privateID = typeof payload.chat === 'string' && /^[1-9][0-9]{0,15}$/.test(payload.chat);
    if (!privateID && (payload.chat !== undefined || method !== 'draftResetDM')) return failure('invalid_private_chat');
    let text;
    if (method !== 'verifyPrivateChat') {
      if (typeof payload.match !== 'string' || !/^[A-Za-z0-9_-]{1,120}$/.test(payload.match)) return failure('invalid_match');
      const matchURL = 'https://aoe4.dorhamapp.ir/player/match/' + payload.match + '/draft';
      text = method === 'draftReadyDM'
        ? 'حریفت برای درفت آماده است. برای شروع، وارد همین مچ شو و «آماده‌ام» را بزن.\n' + matchURL
        : 'حریفت درخواست ریست درفت داده است. برای بررسی درخواست وارد مچ شو.\n' + matchURL + '#draft-reset';
      if (!privateID) return sendResetToGroup_(token, group, payload, text);
    } else {
      if (!/^[A-Za-z0-9_-]{8}$/.test(payload.code) || !/^[A-Za-z0-9_]{3,64}$/.test(payload.handle)) return failure('invalid_verification');
      const lookup = UrlFetchApp.fetch('https://api.telegram.org/bot' + token + '/getChat', {
        method:'post', contentType:'application/json', payload:JSON.stringify({chat_id:payload.chat}), muteHttpExceptions:true
      });
      const user = JSON.parse(lookup.getContentText()).result;
      if (!user || user.type !== 'private' || String(user.id) !== payload.chat ||
          String(user.username || '').toLowerCase() !== payload.handle.toLowerCase()) return failure('chat_mismatch');
      text = 'کد اتصال تلگرام به حساب AoE4 Hub (۱۰ دقیقه اعتبار)\n' + payload.code;
    }
    method = 'sendMessage';
    telegramBody = {chat_id:payload.chat, text:text, link_preview_options:{is_disabled:true}};
  } else if (method === 'sendPoll' || method === 'sendMessage') {
    if (!/^-?[0-9]{1,20}$|^@[A-Za-z0-9_]{5,64}$/.test(chat)) return failure('chat_not_configured');
    if (method === 'sendPoll') {
      if (!validText_(payload.question, 300) || !Array.isArray(payload.options) ||
          payload.options.length !== 2 ||
          !payload.options.every(option => option && validText_(option.text, 100))) {
        return failure('invalid_poll');
      }
      telegramBody = {
        chat_id: chat, question: payload.question, is_anonymous: false,
        options: payload.options.map(option => ({text: option.text}))
      };
    } else {
      if (!validText_(payload.text, 1000)) return failure('invalid_message');
      telegramBody = {chat_id: chat, text: payload.text};
    }
  }

  let response, result;
  try {
    response = UrlFetchApp.fetch('https://api.telegram.org/bot' + token + '/' + method, {
      method: 'post', contentType: 'application/json', payload: JSON.stringify(telegramBody),
      followRedirects: false, muteHttpExceptions: true, validateHttpsCertificates: true
    });
    result = JSON.parse(response.getContentText());
  } catch (_) { return failure('telegram_unavailable'); }

  if (response.getResponseCode() !== 200 || !result || result.ok !== true || !result.result) {
    if (request.action === 'draftResetDM' && result && (result.error_code === 403 ||
      (result.error_code === 400 && /chat not found|user is deactivated/i.test(result.description || '')))) {
      return sendResetToGroup_(token, group, payload, telegramBody.text);
    }
    return failure('telegram_rejected');
  }
  if (method === 'sendPoll') {
    const id = result.result.poll && result.result.poll.id;
    if (typeof id !== 'string' || !/^[0-9]{1,40}$/.test(id)) return failure('unconfirmed_poll');
    return {ok: true, pollID: id};
  }
  return {ok: true};
}

function resolveResetGroup_(token, group) {
  if (!/^(?:-[1-9][0-9]{0,15}|@[a-zA-Z0-9_]{5,32})$/.test(group)) return '';
  const reply = UrlFetchApp.fetch('https://api.telegram.org/bot' + token + '/getChat', {
    method:'post', contentType:'application/json', payload:JSON.stringify({chat_id:group}), muteHttpExceptions:true
  });
  const chat = JSON.parse(reply.getContentText()).result;
  return chat && ['group','supergroup'].includes(chat.type) ? String(chat.id) : '';
}

function sendResetToGroup_(token, group, payload, text) {
  let mention;
  if (typeof payload.handle === 'string' && /^[a-zA-Z0-9_]{3,32}$/.test(payload.handle)) mention = '@' + payload.handle;
  else if (typeof payload.chat === 'string' && /^[1-9][0-9]{0,15}$/.test(payload.chat)) mention = '<a href="tg://user?id=' + payload.chat + '">بازیکن</a>';
  else return {ok:false, code:'missing_recipient'};
  const target = resolveResetGroup_(token, group);
  if (!target) return {ok:false, code:'group_not_configured'};
  const reply = UrlFetchApp.fetch('https://api.telegram.org/bot' + token + '/sendMessage', {
    method:'post', contentType:'application/json', muteHttpExceptions:true,
    payload:JSON.stringify({chat_id:target, text:mention + '\n' + text, parse_mode:'HTML', link_preview_options:{is_disabled:true}})
  });
  return JSON.parse(reply.getContentText()).ok === true ? {ok:true} : {ok:false,code:'telegram_rejected'};
}

function equalSignature_(left, right) {
  if (left.length !== right.length) return false;
  let difference = 0;
  for (let i = 0; i < left.length; i++) difference |= left.charCodeAt(i) ^ right.charCodeAt(i);
  return difference === 0;
}

function reserveNonce_(properties, nonce, signedAt, now) {
  const lock = LockService.getScriptLock();
  if (!lock.tryLock(2000)) return 'relay_busy';
  try {
    const key = 'AOE4_RECENT_NONCES';
    const recent = JSON.parse(properties.getProperty(key) || '[]')
      .filter(entry => entry[1] + RELAY_WINDOW >= now);
    if (recent.some(entry => entry[0] === nonce)) return 'replayed_request';
    if (recent.length >= 100) return 'relay_busy';
    recent.push([nonce, signedAt]);
    properties.setProperty(key, JSON.stringify(recent));
    return '';
  } finally {
    lock.releaseLock();
  }
}

function validText_(text, max) {
  return typeof text === 'string' && text.trim().length > 0 && Array.from(text).length <= max;
}

function relayResponse_(data) {
  return ContentService.createTextOutput(JSON.stringify(data)).setMimeType(ContentService.MimeType.JSON);
}
