const {test} = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const secret = 'relay-test-configuration-placeholder-a1234567';

function fixture(respond) {
  const store = new Map([
    ['AOE4_RELAY_SECRET', secret],
    ['AOE4_TELEGRAM_BOT_TOKEN', '999999:token-for-mocked-integration'],
    ['AOE4_TELEGRAM_CHAT_ID', '-100000000001'],
  ]);
  const calls = [];
  const context = vm.createContext({
    ContentService: {MimeType:{JSON:'json'}, createTextOutput: value => ({setMimeType: () => value})},
    PropertiesService: {getScriptProperties: () => ({
      getProperty: key => store.get(key),
      setProperty: (key, value) => store.set(key,value),
    })},
    LockService: {getScriptLock: () => ({tryLock: () => true, releaseLock() {}})},
    Utilities: {
      Charset:{UTF_8:'UTF-8'},
      base64EncodeWebSafe: bytes => Buffer.from(bytes).toString('base64url'),
      computeHmacSha256Signature: (value, key) => crypto.createHmac('sha256',key).update(value).digest(),
      base64DecodeWebSafe: value => Buffer.from(value,'base64url'),
      newBlob: data => ({getDataAsString: () => data.toString('utf8')}),
    },
    UrlFetchApp: {fetch(url, options) {
      calls.push({url, options});
      if (respond) { const result=respond(url, JSON.parse(options.payload)); return {getResponseCode:()=>result.error_code || 200,getContentText:()=>JSON.stringify(result)}; }
      return {getResponseCode: () => 200, getContentText: () => '{"ok":true,"result":{"poll":{"id":"123456"}}}'};
    }},
  });
  new vm.Script(fs.readFileSync(path.join(__dirname,'Code.gs'),'utf8')).runInContext(context);
  const invoke = body => JSON.parse(context.doPost({postData:{contents:JSON.stringify(body)}}));
  return {invoke,calls};
}

function sign(action,payload,skew=0) {
  const time = Math.floor(Date.now()/1000)+skew;
  const nonce = crypto.randomBytes(16).toString('base64url');
  const packed = Buffer.from(JSON.stringify(payload)).toString('base64url');
  const input = [1,time,nonce,action,packed].join('\n');
  return {v:1,time,nonce,action,payload:packed,
    signature:crypto.createHmac('sha256',secret).update(input).digest('base64url')};
}

test('authenticates, keeps publications in the configured chat, and blocks replay', () => {
  const {invoke,calls}=fixture();
  const signed=sign('sendPoll',{question:'Winner?', options:[{text:'One'},{text:'Two'}], chat_id:'@other_room'});
  assert.deepEqual(invoke(signed),{ok:true,pollID:'123456'});
  assert.equal(JSON.parse(calls[0].options.payload).chat_id,'-100000000001');
  assert.equal(JSON.parse(calls[0].options.payload).is_anonymous,false);
  assert.equal(calls[0].options.followRedirects,false);
  assert.equal(invoke(signed).code,'replayed_request');
  assert.equal(calls.length,1);
});

test('rejects expired, altered and unsupported requests before a Telegram connection', () => {
  const {invoke,calls}=fixture();
  assert.equal(invoke(sign('getMe',{},-100)).code,'unauthorized');
  const altered=sign('sendMessage',{text:'Test'});
  altered.payload=Buffer.from('{"text":"changed"}').toString('base64url');
  assert.equal(invoke(altered).code,'unauthorized');
  assert.equal(invoke(sign('setWebhook',{})).code,'invalid_request');
  assert.equal(invoke(sign('sendPoll',{question:'Winner?',options:[{text:'Only choice'}]})).code,'invalid_poll');
  assert.equal(calls.length,0);
});

test('reset DMs target only a positive private chat and link to the fixed match route', () => {
  const {invoke,calls}=fixture();
  assert.equal(invoke(sign('draftResetDM',{chat:'-100111',match:'m'})).ok,false);
  assert.equal(invoke(sign('draftResetDM',{chat:'12345',match:'../login'})).ok,false);
  assert.equal(invoke(sign('privateChatReady',{})).ok,true);
  assert.equal(calls.length,1);
  assert.equal(invoke(sign('draftResetDM',{chat:'12345',match:'fixture_2'})).ok,true);
  const payload=JSON.parse(calls.at(-1).options.payload);
  assert.equal(payload.chat_id,'12345');
  assert.match(payload.text,/https:\/\/aoe4\.dorhamapp\.ir\/player\/match\/fixture_2\/draft#draft-reset$/);
});

test('mentions the opponent in the configured group after a blocked DM', () => {
  const {invoke,calls}=fixture((url,body) => {
    if(url.endsWith('/getChat'))return {ok:true,result:{id:-100000000001,type:'supergroup'}};
    if(body.chat_id==='12345')return {ok:false,error_code:403};
    return {ok:true,result:{message_id:1}};
  });
  assert.equal(invoke(sign('draftResetDM',{chat:'12345',handle:'PlayerOne',match:'fixture_2'})).ok,true);
  const post=JSON.parse(calls.at(-1).options.payload);
  assert.equal(post.chat_id,'-100000000001');
  assert.match(post.text,/@PlayerOne/);
  assert.equal(calls.length,3);
});

test('ready notifications use a private chat and the direct match URL', () => {
  const {invoke,calls}=fixture();
  assert.equal(invoke(sign('draftReadyDM',{chat:'-100111',match:'fixture_2'})).code,'invalid_private_chat');
  assert.equal(invoke(sign('draftReadyDM',{chat:'12345',match:'../login'})).code,'invalid_match');
  assert.equal(calls.length,0);
  assert.equal(invoke(sign('draftReadyDM',{chat:'12345',match:'fixture_2'})).ok,true);
  assert.equal(calls.length,1);
  const post=JSON.parse(calls[0].options.payload);
  assert.equal(post.chat_id,'12345');
  assert.match(post.text,/https:\/\/aoe4\.dorhamapp\.ir\/player\/match\/fixture_2\/draft$/);
});
