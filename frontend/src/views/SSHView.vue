<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { KeyRound, Server, Plus, Wifi, AlertTriangle, Trash2, LockKeyhole, Pencil } from 'lucide-vue-next';
import { api } from '../api';
import Modal from '../components/Modal.vue';
import EmptyState from '../components/EmptyState.vue';

const tab = ref<'keys' | 'servers'>('servers');
const credentials = ref<any[]>([]), connections = ref<any[]>([]);
const modal = ref(''), busy = ref<number>(), message = ref(''), error = ref('');
const editingKey = ref<number>(), editingConnection = ref<number>(), saving = ref(false);
const originalAuthType = ref('key');
const emptyKey = () => ({ name: '', private_key: '', passphrase: '', clear_passphrase: false });
const emptyConnection = () => ({ name: '', host: '', port: 22, username: '', auth_type: 'key', credential_id: 0, password: '', timeout_seconds: 10 });
const keyForm = ref(emptyKey()), connForm = ref(emptyConnection());
const needsPassword = computed(() => !editingConnection.value || originalAuthType.value !== 'password');

async function load() {
  const [keys, servers] = await Promise.all([api<any[]>('/api/ssh-credentials'), api<any[]>('/api/ssh-connections')]);
  credentials.value = keys || [];
  connections.value = servers || [];
}
function close() {
  if (saving.value) return;
  modal.value = '';
  keyForm.value = emptyKey();
  connForm.value = emptyConnection();
  editingKey.value = editingConnection.value = undefined;
  error.value = '';
}
function openKey(key?: any) {
  close();
  editingKey.value = key?.id;
  keyForm.value = { ...emptyKey(), name: key?.name || '' };
  modal.value = 'key';
}
function openConnection(connection?: any) {
  close();
  editingConnection.value = connection?.id;
  originalAuthType.value = connection?.auth_type || 'key';
  connForm.value = connection ? {
    name: connection.name, host: connection.host, port: connection.port,
    username: connection.username, auth_type: connection.auth_type || 'key',
    credential_id: connection.credential_id, password: '', timeout_seconds: connection.timeout_seconds,
  } : emptyConnection();
  modal.value = 'server';
}
async function saveKey() {
  if (saving.value) return;
  saving.value = true;
  error.value = '';
  try {
    await api(editingKey.value ? `/api/ssh-credentials/${editingKey.value}` : '/api/ssh-credentials', {
      method: editingKey.value ? 'PUT' : 'POST',
      body: JSON.stringify({ ...keyForm.value, passphrase: keyForm.value.clear_passphrase ? '' : keyForm.value.passphrase }),
    });
  } catch (e: any) { error.value = e.message; return; }
  finally { saving.value = false; }
  close();
  await load();
}
async function saveConnection() {
  if (saving.value) return;
  saving.value = true;
  error.value = '';
  try {
    const payload = { ...connForm.value };
    if (payload.auth_type === 'key') payload.password = '';
    else payload.credential_id = 0;
    await api(editingConnection.value ? `/api/ssh-connections/${editingConnection.value}` : '/api/ssh-connections', {
      method: editingConnection.value ? 'PUT' : 'POST', body: JSON.stringify(payload),
    });
  } catch (e: any) { error.value = e.message; return; }
  finally { saving.value = false; }
  close();
  await load();
}
async function test(connection: any) {
  busy.value = connection.id;
  message.value = '';
  try {
    await api(`/api/ssh-connections/${connection.id}/test`, { method: 'POST' });
    message.value = `${connection.name} 连接成功`;
  } catch (e: any) { message.value = e.message; }
  finally { busy.value = undefined; }
}
async function remove(kind: string, id: number) {
  await api(`/${kind}/${id}`, { method: 'DELETE' });
  await load();
}
onMounted(load);
</script>

<template>
  <div class="page-heading">
    <div><h1>SSH 资源</h1><p>集中管理工作流使用的服务器连接、密码和共享私钥。</p></div>
    <button class="btn" @click="tab === 'keys' ? openKey() : openConnection()"><Plus />{{ tab === 'keys' ? '添加私钥' : '添加服务器' }}</button>
  </div>
  <div class="notice notice-warning"><AlertTriangle /><div><b>主机密钥校验已关闭</b><p>当前连接无法防御中间人攻击，请仅连接可信网络中的服务器。</p></div></div>
  <div class="tabs">
    <button :class="{ active: tab === 'servers' }" @click="tab = 'servers'"><Server />服务器连接 <span>{{ connections.length }}</span></button>
    <button :class="{ active: tab === 'keys' }" @click="tab = 'keys'"><KeyRound />公用私钥 <span>{{ credentials.length }}</span></button>
  </div>
  <p v-if="message" class="toast-inline" role="status">{{ message }}</p>
  <div v-if="tab === 'servers'" class="resource-grid">
    <article v-for="connection in connections" :key="connection.id" class="card resource-card ssh-resource">
      <div class="card-icon"><LockKeyhole v-if="connection.auth_type === 'password'" /><Server v-else /></div>
      <div class="grow"><h3>{{ connection.name }}</h3><p>{{ connection.username }}@{{ connection.host }}:{{ connection.port }}</p><small>{{ connection.auth_type === 'password' ? '密码认证' : '私钥认证' }} · 超时 {{ connection.timeout_seconds }} 秒</small></div>
      <div class="ssh-actions">
        <button class="btn secondary small-btn" :disabled="busy === connection.id" @click="test(connection)"><Wifi />{{ busy === connection.id ? '测试中…' : '测试' }}</button>
        <button class="btn secondary small-btn" :aria-label="`编辑服务器 ${connection.name}`" @click="openConnection(connection)"><Pencil />编辑</button>
        <button class="icon-btn danger-text" :aria-label="`删除服务器 ${connection.name}`" @click="remove('api/ssh-connections', connection.id)"><Trash2 /></button>
      </div>
    </article>
    <EmptyState v-if="!connections.length" title="暂无服务器连接" text="可使用密码认证，或先添加公用私钥。" />
  </div>
  <div v-else class="resource-grid">
    <article v-for="key in credentials" :key="key.id" class="card resource-card ssh-resource">
      <div class="card-icon"><KeyRound /></div>
      <div class="grow"><h3>{{ key.name }}</h3><p class="mono">{{ key.fingerprint }}</p><small>创建于 {{ new Date(key.created_at).toLocaleString() }}</small></div>
      <div class="ssh-actions">
        <button class="btn secondary small-btn" :aria-label="`编辑私钥 ${key.name}`" @click="openKey(key)"><Pencil />编辑</button>
        <button class="icon-btn danger-text" :aria-label="`删除私钥 ${key.name}`" @click="remove('api/ssh-credentials', key.id)"><Trash2 /></button>
      </div>
    </article>
    <EmptyState v-if="!credentials.length" title="暂无公用私钥" text="私钥将加密保存，明文不会通过接口返回。" />
  </div>
  <Modal :model-value="modal === 'key'" :title="editingKey ? '编辑公用私钥' : '添加公用私钥'" :locked="saving" @update:model-value="close" description="私钥和口令加密保存，明文不会通过接口返回。">
    <form @submit.prevent="saveKey">
      <fieldset :disabled="saving">
        <label>名称<input v-model="keyForm.name" required /></label>
        <label>私钥<textarea v-model="keyForm.private_key" :required="!editingKey" rows="9" :placeholder="editingKey ? '留空保留原私钥' : '-----BEGIN OPENSSH PRIVATE KEY-----'"></textarea></label>
        <label>口令（可选）<input v-model="keyForm.passphrase" type="password" :disabled="keyForm.clear_passphrase" :placeholder="editingKey ? '留空保留原口令' : '私钥的解密口令'" autocomplete="new-password" /></label>
        <label v-if="editingKey" class="clear-passphrase"><input v-model="keyForm.clear_passphrase" type="checkbox" />清除已保存的口令</label>
        <p v-if="editingKey" class="ssh-help">更换私钥后，所有使用此私钥的服务器连接都会使用新私钥。若新私钥无口令，请勾选清除口令。</p>
        <p v-if="error" class="error" role="alert">{{ error }}</p>
        <div class="panel-actions"><button type="button" class="btn secondary" @click="close">取消</button><button class="btn">{{ saving ? '正在保存…' : '保存私钥' }}</button></div>
      </fieldset>
    </form>
  </Modal>
  <Modal :model-value="modal === 'server'" :title="editingConnection ? '编辑服务器' : '添加服务器'" :locked="saving" @update:model-value="close" description="连接将供 SFTP 上传和 SSH 命令模块使用。">
    <form @submit.prevent="saveConnection">
      <fieldset :disabled="saving">
        <label>名称<input v-model="connForm.name" required /></label>
        <div class="form-grid"><label>主机<input v-model="connForm.host" required /></label><label>端口<input v-model.number="connForm.port" type="number" min="1" max="65535" required /></label></div>
        <label>用户名<input v-model="connForm.username" required /></label>
        <label>认证方式<select v-model="connForm.auth_type"><option value="key">公用私钥</option><option value="password">密码</option></select></label>
        <label v-if="connForm.auth_type === 'key'">认证私钥<select v-model.number="connForm.credential_id" required><option :value="0" disabled>选择私钥</option><option v-for="key in credentials" :key="key.id" :value="key.id">{{ key.name }}</option></select></label>
        <label v-else>登录密码<input v-model="connForm.password" type="password" :required="needsPassword" :placeholder="needsPassword ? '输入登录密码' : '留空保留原密码'" autocomplete="new-password" /><small>密码加密保存，接口不会返回。</small></label>
        <label>连接超时（秒）<input v-model.number="connForm.timeout_seconds" type="number" min="1" required /></label>
        <p v-if="error" class="error" role="alert">{{ error }}</p>
        <div class="panel-actions"><button type="button" class="btn secondary" @click="close">取消</button><button class="btn">{{ saving ? '正在保存…' : '保存服务器' }}</button></div>
      </fieldset>
    </form>
  </Modal>
</template>

<style scoped>
fieldset { border: 0; padding: 0; margin: 0; min-width: 0; }
.ssh-resource { flex-wrap: wrap; }
.ssh-resource .grow { min-width: 0; overflow-wrap: anywhere; }
.ssh-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.clear-passphrase { display: flex; align-items: center; gap: 8px; }
.ssh-help { color: var(--muted); font-size: 12px; line-height: 1.6; }
</style>
