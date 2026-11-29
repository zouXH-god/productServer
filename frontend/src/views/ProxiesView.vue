<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Plus, Server, Trash2 } from 'lucide-vue-next'
import { api } from '../api'
import Modal from '../components/Modal.vue'

interface ProxyNode { id: number; name: string; url: string; username: string; password_set: boolean; enabled: boolean; available: boolean; health_status: 'disabled' | 'pending' | 'stale' | 'available' | 'unavailable'; last_checked_at: string | null; last_check_error: string }
const healthLabels = { disabled: '已禁用', pending: '待检测', stale: '检测已过期', available: '可用', unavailable: '不可用' }
const nodes = ref<ProxyNode[]>([]), open = ref(false), editing = ref<ProxyNode>(), error = ref(''), busy = ref(false)
const defaults = () => ({ name: '', url: '', username: '', password: '', clear_auth: false, enabled: true })
const form = ref(defaults())
async function load() { nodes.value = await api<ProxyNode[]>('/api/admin/proxies') }
async function refresh() {
  try { await load(); if (!open.value) error.value = '' }
  catch (e: any) { if (!open.value) error.value = e.message }
}
function edit(node?: ProxyNode) {
  editing.value = node; error.value = ''
  form.value = node ? { ...defaults(), name: node.name, url: node.url, username: node.username, enabled: node.enabled } : defaults()
  open.value = true
}
async function save() {
  busy.value = true; error.value = ''
  try {
    await api(editing.value ? `/api/admin/proxies/${editing.value.id}` : '/api/admin/proxies', { method: editing.value ? 'PUT' : 'POST', body: JSON.stringify(form.value) })
    open.value = false; await load()
  } catch (e: any) { error.value = e.message } finally { busy.value = false }
}
async function toggle(node: ProxyNode) {
  try { await api(`/api/admin/proxies/${node.id}`, { method: 'PUT', body: JSON.stringify({ ...node, enabled: !node.enabled }) }); await load() }
  catch (e: any) { error.value = e.message }
}
async function remove(node: ProxyNode) {
  if (!confirm(`删除代理“${node.name}”？`)) return
  try { await api(`/api/admin/proxies/${node.id}`, { method: 'DELETE' }); await load() }
  catch (e: any) { error.value = e.message }
}
let refreshTimer: ReturnType<typeof setInterval> | undefined
onMounted(() => { void refresh(); refreshTimer = setInterval(() => { void refresh() }, 15000) })
onUnmounted(() => clearInterval(refreshTimer))
</script>

<template>
  <div class="page-heading"><div><h1>网络代理</h1><p>每分钟检查代理端口连接，仅向 CI 下发启用且可用的节点。CI 上传前再测速选路。</p></div><button class="btn" @click="edit()"><Plus />添加代理</button></div>
  <p v-if="error && !open" class="error" role="alert">{{ error }}</p>
  <p v-if="!nodes.length" class="card panel-card">尚未添加代理，CI 将使用直连上传。</p>
  <div class="resource-grid managed-resource-grid"><article v-for="node in nodes" :key="node.id" class="card resource-card">
    <span class="card-icon"><Server /></span><div class="grow"><h3>{{ node.name }}</h3><p>{{ node.url }}</p><small>{{ node.enabled ? '已启用' : '已禁用' }} · {{ node.username ? `认证用户：${node.username}` : '无认证' }}{{ node.password_set ? ' · 密码已设置' : '' }}</small></div>
    <div class="resource-health"><span class="badge" data-health-status>{{ healthLabels[node.health_status] || '待检测' }}</span><small v-if="node.last_checked_at">最近检测：{{ new Date(node.last_checked_at).toLocaleString() }}</small><small v-if="node.last_check_error" class="danger-text">{{ node.last_check_error }}</small></div>
    <div class="resource-actions"><button class="btn secondary small-btn" @click="toggle(node)">{{ node.enabled ? '禁用' : '启用' }}</button>
    <button class="btn secondary small-btn" @click="edit(node)">编辑</button><button class="icon-btn danger-text" :aria-label="`删除代理 ${node.name}`" :title="`删除${node.name}`" @click="remove(node)"><Trash2 /></button></div>
  </article></div>
  <Modal v-model="open" :title="editing ? '编辑代理' : '添加代理'">
    <form @submit.prevent="save">
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <label>名称<input v-model="form.name" required maxlength="150" /></label>
      <label>HTTP 代理地址<input v-model="form.url" required placeholder="http://proxy.example.com:8080" /></label>
      <label>用户名（可选）<input v-model="form.username" :disabled="form.clear_auth" autocomplete="off" /></label>
      <label>密码（可选）<input v-model="form.password" :disabled="form.clear_auth" type="password" autocomplete="new-password" :placeholder="editing?.password_set ? '留空保留原密码' : ''" /></label>
      <label v-if="editing" class="checkbox-row"><input v-model="form.clear_auth" type="checkbox" />清除用户名和密码</label>
      <label class="checkbox-row"><input v-model="form.enabled" type="checkbox" />启用</label>
      <p>保存后立即检测，最长等待 10 秒。检测通过且启用的节点会下发给持有有效项目 Token 的 CI；待检测、不可用或检测超过 3 分钟的节点不下发。连通性检测从后端连接代理 TCP 端口，不验证代理认证或 CI 侧网络。</p>
      <div class="panel-actions"><button class="btn secondary" type="button" @click="open = false">取消</button><button class="btn" :disabled="busy">{{ busy ? '保存中…' : '保存' }}</button></div>
    </form>
  </Modal>
</template>
