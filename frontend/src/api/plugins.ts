import { authenticatedAPI as api } from "./client";
import { NAVIGATION_CHANGED } from '../utils/navigationEvents';
const changedPlugin = (plugin: Plugin) => { if (typeof window !== 'undefined') window.dispatchEvent(new Event(NAVIGATION_CHANGED)); return plugin; };
export type Surface = "public" | "account" | "admin";
export interface PluginPage {
  menu?: { parent_id?: string; icon?: string; position?: number; hidden?: boolean };
  id: string;
  surface: Surface;
  title: string;
  purpose?: string;
}
export interface PluginSlotContribution {
  id: string;
  surface: Surface;
  slot: string;
  title: string;
  entrypoint: string;
}
export interface PluginVersion {
  id: string;
  version: string;
  digest: string;
  created_at: string;
}
export interface PluginMigration { id: string; epoch: number; version: number; checksum: string; digest: string; actor: string; created_at: string }
export interface PluginConfigSchemaProperty {
  type: 'string' | 'number' | 'integer' | 'boolean'
  title?: string
  description?: string
  enum?: Array<string | number>
  format?: string
  placeholder?: string
  default?: string | number | boolean
  minimum?: number
  maximum?: number
  'x-secret'?: boolean
}
export interface PluginConfigSchema {
  type: 'object'
  title?: string
  description?: string
  required?: string[]
  properties: Record<string, PluginConfigSchemaProperty>
}
export interface PluginLogEntry {
  timestamp: string
  stream: string
  message: string
}
export interface PluginLogsView {
  plugin_id: string
  lines: PluginLogEntry[]
  truncated: boolean
}
export interface Plugin {
  admission: { accepted: boolean; capabilities: string[] };
  data: { version: number; target_version: number; epoch: number; revision: number; stored: boolean; compatible: boolean; migration_required: boolean };
  id: string;
  name: string;
  version: string;
  version_id: string;
  digest: string;
  publisher: string;
  state: string;
  enabled: boolean;
  generation: number;
  config_revision: number;
  last_error: string;
  manifest: {
    data?: { version: number; min_compatible_version: number; migrations: Array<{ version: number; changes: Array<{ target: string; operation: string; key: string; to?: string }> }> };
    config_schema?: PluginConfigSchema;
    description?: string;
    surfaces: Surface[];
    capabilities: string[];
    components: { server?: unknown };
    contributions: { pages: PluginPage[]; slots?: PluginSlotContribution[]; tasks?: { id: string; title: string; interval_seconds: number; timeout_seconds: number }[] };
  };
  compatibility: { compatible: boolean; tested: boolean; reason: string; warning?: string };
  versions: PluginVersion[];
}
export interface MarketEntry {
  product_id?: string;
  discovery_only?: boolean;
  repository?: string;
  public_key?: string;
  release_source?: { type: string; metadata_asset: string };
  id: string;
  name: string;
  description: string;
  license?: string;
  maintainers?: string[];
  homepage?: string;
  documentation?: string;
  security?: string;
  version?: string;
  publisher: string;
  sha256?: string;
  surfaces: Surface[];
  capabilities?: string[];
}
export interface Market {
  kind?: "registry" | "signed";
  source_url?: string;
  snapshot_version?: string;
  generated_at?: string;
  notice?: string;
  configured: boolean;
  entries: MarketEntry[];
  expires_at: string;
}
export interface MarketArtifact { platform: string; url: string; sha256: string; size: number }
export type MarketReleaseChannel = "stable" | "rc" | "dev";
export interface MarketRelease { version: string; channel: MarketReleaseChannel; title?: string; notes?: string; url?: string; published_at?: string; artifacts: MarketArtifact[] }
export interface MarketDetail {
  entry: MarketEntry; platform: string; notice?: string;
  release?: MarketRelease;
  releases?: MarketRelease[];
  installed?: { version: string; digest: string; state: string; capabilities?: string[]; surfaces?: string[] };
}
export const fetchMarketDetail = (id: string, version = '', signal?: AbortSignal) => api.get(`/admin/plugin-market/${encodeURIComponent(id)}`, { params: version ? { version } : undefined, signal, timeout: 60_000 }).then(data<MarketDetail>);
export const previewMarketPlugin = (id: string, version: string, signal?: AbortSignal) => api.post(`/admin/plugin-market/${encodeURIComponent(id)}/inspect`, undefined, { params: { version }, signal, timeout: 60_000 }).then(data<ImportPreview>);
export const confirmMarketPlugin = (id: string, version: string, preview: ImportPreview, trust: boolean, migratePublisher = false) => api.post(`/admin/plugin-market/${encodeURIComponent(id)}/install`, { version, digest: preview.digest, fingerprint: trust || migratePublisher ? preview.fingerprint : '', publisher_migration: migratePublisher ? preview.publisher_migration?.confirmation || '' : '' }, { timeout: 60_000 }).then(data<Plugin>).then(changedPlugin);
export interface PluginSession {
  token: string;
  bridge_token: string;
  plugin_id: string;
  page_id: string;
  slot_id?: string;
  slot?: string;
  target_user_id?: number;
  surface: Surface;
  purpose: string;
  url: string;
  generation: number;
  expires_at: string;
}
export interface CatalogPage {
  plugin_id: string;
  page: PluginPage;
  generation: number;
}
export interface CatalogSlot {
  config_revision?: number;
  availability?: "ready" | "unavailable";
  presentation?: "frame" | "identity";
  reserved_height?: number;
  providers?: { id: string; name: string }[];
  plugin_id: string;
  slot: PluginSlotContribution;
  generation: number;
}
export interface ConfigView {
  revision: number;
  configured: boolean;
}
const data = <T>(r: { data: { data: T } }) => r.data.data;
export const fetchPlugins = (signal?: AbortSignal) =>
  api.get("/admin/plugins", { signal }).then(data<Plugin[]>);
export interface ImportPreview {
  manifest: Plugin['manifest'] & { id: string; name: string; version: string };
  publisher: string; public_key: string; fingerprint: string; digest: string; trusted: boolean;
  compatibility: Plugin['compatibility'];
  publisher_migration?: { from_publisher: string; to_publisher: string; from_version_id: string; previous_state: string; generation: number; confirmation: string };
}
export const previewPlugin = (file: File, publicKey = '') => api.post('/admin/plugins', file, {
  params: { inspect: true }, headers: { 'Content-Type': 'application/octet-stream', 'X-Plugin-Public-Key': publicKey.trim() }, timeout: 60_000,
}).then(data<ImportPreview>);
export const importPlugin = (file: File, preview?: ImportPreview, trust = false, migratePublisher = false) => api.post('/admin/plugins', file, {
  headers: { 'Content-Type': 'application/octet-stream', 'X-Plugin-Public-Key': preview?.public_key || '',
    'X-Plugin-Digest': preview?.digest || '', 'X-Plugin-Trust-Fingerprint': trust || migratePublisher ? preview?.fingerprint || '' : '',
    'X-Plugin-Publisher-Migration': migratePublisher ? preview?.publisher_migration?.confirmation || '' : '' },
  timeout: 60_000,
}).then(data<Plugin>).then(changedPlugin);
export type PluginLifecycleAction = 'enable' | 'disable' | 'uninstall' | 'purge_data';
export const pluginAction = (
  p: Plugin,
  action: PluginLifecycleAction,
  acceptUntested = false,
) =>
  api
    .post(
      `/admin/plugins/${p.id}/actions/${action}`,
      {
        generation: p.generation,
        accept_untested: acceptUntested,
      },
      { timeout: 60_000 },
    )
    .then(data<Plugin>).then(changedPlugin);
export const fetchPluginConfig = (id: string, signal?: AbortSignal) =>
  api.get(`/admin/plugins/${id}/config`, { signal }).then(data<ConfigView>);
export const savePluginConfig = (
  id: string,
  revision: number,
  config: unknown,
) =>
  api
    .put(`/admin/plugins/${id}/config`, { revision, config })
    .then(data<ConfigView>);
export const testPluginConfig = (id: string) =>
  api.post(`/admin/plugins/${id}/test`);
export const fetchPluginOperations = (id: string, signal?: AbortSignal) =>
  api
    .get(`/admin/plugins/${id}/operations`, { signal })
    .then(
      data<
        Array<{
          id: string;
          action: string;
          previous_publisher?: string; publisher?: string; signing_key_fingerprint?: string; package_digest?: string;
          state: string;
          actor: string;
          message: string;
          created_at: string;
        }>
      >,
    );
export const fetchPluginLogs = (id: string, signal?: AbortSignal) =>
  api.get(`/admin/plugins/${id}/logs`, { signal }).then(data<PluginLogsView>);
export const fetchPluginMarket = (signal?: AbortSignal) =>
  api.get("/admin/plugin-market", { signal }).then(data<Market>);
export const installMarketPlugin = (entry: MarketEntry) =>
  api
    .post(
      "/admin/plugin-market",
      { id: entry.id, digest: entry.sha256 },
      { timeout: 60_000 },
    )
    .then(data<Plugin>).then(changedPlugin);
export const fetchPluginPages = (surface: Surface, signal?: AbortSignal) =>
  api
    .get("/plugin-ui/catalog", { params: { surface }, signal })
    .then(data<CatalogPage[]>);
export const fetchPluginSlots = (surface: Surface, slot: string, signal?: AbortSignal) =>
  api
    .get("/plugin-ui/slots", { params: { surface, slot }, signal })
    .then(data<CatalogSlot[]>);
export const createPluginSession = (
  id: string,
  page: string,
  surface: Surface,
  configuration = false,
  signal?: AbortSignal,
) =>
  api
    .post(
      `/plugin-ui/${id}/session`,
      { page, surface, configuration },
      { signal },
    )
    .then(data<PluginSession>);
export const createPluginSlotSession = (
  id: string,
  contribution: PluginSlotContribution,
  targetUserID = 0,
  signal?: AbortSignal,
) =>
  api
    .post(
      `/plugin-ui/${id}/slot-session`,
      { id: contribution.id, slot: contribution.slot, surface: contribution.surface, target_user_id: targetUserID },
      { signal },
    )
    .then(data<PluginSession>);
export const pluginBridge = (
  session: PluginSession,
  type: string,
  payload: Record<string, unknown> = {},
  signal?: AbortSignal,
  confirmation?: string,
) =>
  api
    .post(
      "/plugin-ui/bridge",
      { ...payload, type },
      { timeout: 35_000, headers: { "X-Plugin-Session": session.token, ...(confirmation ? { "X-ZBoard-Account-Confirmation": confirmation } : {}) }, signal },
    )
    .then(data<Record<string, unknown>>);
export const pluginPagePath = (surface: Surface, id: string, page: string) =>
  `${surface === "public" ? "" : `/${surface}`}/extensions/${encodeURIComponent(id)}/${encodeURIComponent(page)}`;
export const surfaceLabel = (s: Surface) =>
  ({ public: "公开前台", account: "用户前台", admin: "管理后台" })[s];
export const pluginStateLabel = (s: string) =>
  ({
    active: "已启用",
    disabled: "已停用",
    failed: "运行异常",
    incompatible: "不兼容",
    uninstalled: "已卸载",
  })[s] || s;

export const revokePluginSession = (session: PluginSession) =>
  api.delete("/plugin-ui/session", {
    headers: { "X-Plugin-Session": session.token },
  });

export const fetchPluginMigrations = (id: string, signal?: AbortSignal) => api.get(`/admin/plugins/${id}/migrations`, { signal }).then(data<PluginMigration[]>);
export const capabilityLabel = (c: string) => ({ 'zboard.ui.page.v1': '展示插件页面', 'zboard.config.v1': '管理自身配置', 'zboard.identity.provider.v1': '验证第三方身份', 'zboard.storage.v1': '读写自身私有数据', 'zboard.task.v1': '注册定时任务' })[c] || c;
export const pluginBusinessLabel = (p: Plugin) => p.manifest.capabilities.includes('zboard.identity.provider.v1') ? '第三方登录与注册' : p.manifest.components.server ? '服务扩展' : '页面扩展';

export interface PluginComposition { revision: string; slots: CatalogSlot[] }
export const fetchPluginComposition = (surface: Surface, signal?: AbortSignal) => api.get('/plugin-ui/composition', { params: { surface }, signal, timeout: 3500 }).then(data<PluginComposition>);
export const startPluginIdentity = (plugin: string, slot: string, provider: string, generation: number, revision: number) => api.post(`/plugin-ui/${encodeURIComponent(plugin)}/identity-start`, {slot_id: slot, provider_id: provider, generation, config_revision: revision}).then(data<{authorization_url: string}>);
