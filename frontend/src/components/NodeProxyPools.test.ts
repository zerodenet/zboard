import {mount,flushPromises} from '@vue/test-utils'
import {beforeEach,describe,expect,it,vi} from 'vitest'
import {poolFixture} from '../utils/proxyPoolGraph.fixture'
import NodeProxyPools from './NodeProxyPools.vue'
import UiSelect from './UiSelect.vue'
const mocks=vi.hoisted(()=>({list:vi.fn(),save:vi.fn(),sync:vi.fn(),remove:vi.fn(),checkDelete:vi.fn(),detail:vi.fn(),runtime:vi.fn(),reference:vi.fn()}))
vi.mock('../api/client',()=>({setNodeProxyPoolReference:mocks.reference,fetchNodeProxyPools:mocks.list,saveNodeProxyPool:mocks.save,syncNodeProxyPool:mocks.sync,deleteNodeProxyPool:mocks.remove,checkResourceDeletion:mocks.checkDelete,fetchNodeProxyPoolConfig:mocks.detail,fetchNodeProxyPoolRuntime:mocks.runtime}))
vi.mock('../utils/feedback',()=>({confirmAction:vi.fn(async()=>true),notify:vi.fn()}))
function render(nodeId=7){return mount(NodeProxyPools,{props:{nodeId},global:{plugins:[],stubs:{teleport:true,RouterLink:{props:['to'],template:'<a :href="String(to)"><slot/></a>'},ModalDialog:{props:['open'],template:'<div v-if="open"><slot/><slot name="footer"/></div>'}}}})}
describe('node shared pools',()=>{
 beforeEach(()=>{vi.clearAllMocks();mocks.list.mockResolvedValue([{id:3,node_id:7,name:'现有池',revision:4,entry_count:2}]);mocks.save.mockResolvedValue({});mocks.sync.mockResolvedValue({});mocks.checkDelete.mockResolvedValue({id:3,name:'现有池',already_deleted:false,blockers:[],warnings:[],effects:['删除此共享代理池']});mocks.remove.mockResolvedValue({});mocks.detail.mockResolvedValue({pool:{id:3,node_id:7,name:'现有池',revision:4},config:poolFixture(),compiled:{}})})
 it('keeps encrypted members when renaming a node pool',async()=>{
  const graph=poolFixture();mocks.detail.mockResolvedValueOnce({pool:{id:3,node_id:7,name:'现有池',revision:4},config:{target:graph.target,outbound_groups:graph.outbound_groups,outbounds:graph.outbounds}})
  const wrapper=render();await flushPromises();expect(mocks.list).toHaveBeenCalledWith(7)
  await wrapper.findAll('button').find(b=>b.text()==='编辑')!.trigger('click');await flushPromises()
  expect(mocks.detail).toHaveBeenCalledWith(3);expect(wrapper.get('input[aria-label="代理节点地址"]').element).toHaveProperty('value','proxy.example')
  await wrapper.get('input').setValue('新名称')
  await wrapper.findAll('button').find(b=>b.text()==='保存代理池')!.trigger('click');await flushPromises()
  expect(mocks.save).toHaveBeenCalledWith(3,{node_id:7,name:'新名称',revision:4})
  wrapper.unmount()
 })
 it('shows a referenced-pool deletion error instead of removing the row',async()=>{
  mocks.checkDelete.mockResolvedValueOnce({id:3,name:'现有池',already_deleted:false,blockers:[{code:'enabled_network_entries',message:'仍有 2 条已启用的前置入口引用该池',href:'/admin/protocols?kind=forward'}],warnings:[],effects:[]})
  const wrapper=render(0);await flushPromises()
  await wrapper.findAll('button').find(b=>b.text()==='删除')!.trigger('click');await flushPromises()
  expect(mocks.checkDelete).toHaveBeenCalledWith('proxy-pool',3)
  expect(wrapper.text()).toContain('仍有 2 条已启用的前置入口引用该池');expect(wrapper.text()).toContain('现有池')
  expect(mocks.remove).not.toHaveBeenCalled();wrapper.unmount()
 })
 it('edits existing credentials and leaves the draft intact when node read fails',async()=>{
  mocks.runtime.mockRejectedValue(new Error('SSH 不可用'))
  const wrapper=render();await flushPromises()
  await wrapper.findAll('button').find(b=>b.text()==='编辑')!.trigger('click');await flushPromises()
  await wrapper.get('input[aria-label="代理密码"]').setValue('changed secret')
  await wrapper.findAll('button').find(b=>b.text()==='读取节点配置')!.trigger('click');await flushPromises()
  expect(wrapper.text()).toContain('SSH 不可用')
  await wrapper.findAll('button').find(b=>b.text()==='保存代理池')!.trigger('click');await flushPromises()
  expect(mocks.save.mock.calls[0]![1].config.outbounds[1].protocol.password).toBe('changed secret')
  wrapper.unmount()
 })
 it('discards delayed secret reads after switching nodes',async()=>{
  let resolve!:(value:any)=>void
  mocks.detail.mockReturnValueOnce(new Promise(r=>{resolve=r}))
  const wrapper=render();await flushPromises()
  await wrapper.findAll('button').find(b=>b.text()==='编辑')!.trigger('click')
  await wrapper.setProps({nodeId:8});await flushPromises()
  resolve({pool:{id:3,node_id:7,name:'old',revision:4},config:poolFixture()});await flushPromises()
  expect(wrapper.find('input[aria-label="代理密码"]').exists()).toBe(false)
  expect(mocks.save).not.toHaveBeenCalled();wrapper.unmount()
 })
 it('creates a subscription-maintained pool without replacing the retained RAW editor contract',async()=>{
  const wrapper=render();await flushPromises()
  await wrapper.findAll('button').find(b=>b.text()==='新建代理池')!.trigger('click');await flushPromises()
  await wrapper.findAll('button').find(b=>b.text()==='订阅维护')!.trigger('click');await flushPromises()
  await wrapper.find('input').setValue('订阅池')
  await wrapper.get('input[aria-label="订阅地址"]').setValue('https://example.com/sub/token')
  expect(wrapper.get('aside[aria-label="订阅格式帮助"] a').attributes('href')).toBe('https://docs.zerodenet.org/projects/zboard/guides/network-fronting')
  expect(wrapper.find('details.pool-subscription-support').exists()).toBe(false)
  await wrapper.findAll('button').find(b=>b.text()==='保存订阅设置')!.trigger('click');await flushPromises()
  expect(mocks.save).toHaveBeenCalledWith(0,expect.objectContaining({node_id:7,name:'订阅池',subscription_url:'https://example.com/sub/token',subscription_format:'auto',subscription_user_agent:'Clash.Meta',auto_sync:false,sync_interval_seconds:86400}))
  expect(mocks.save.mock.calls[0]![1]).not.toHaveProperty('config')
  wrapper.unmount()
 })

 it('shows successful and scheduled sync times and refreshes the successful time after sync',async()=>{
  const previous='2026-09-28T01:30:00Z',latest='2026-09-28T02:40:00Z',next='2026-09-29T01:30:00Z'
  const pool={id:3,node_id:7,name:'订阅池',revision:4,entry_count:1,subscription_configured:true,auto_sync:true,last_sync_at:previous,next_sync_at:next}
  mocks.list.mockResolvedValueOnce([pool]).mockResolvedValueOnce([{...pool,last_sync_at:latest}])
  const wrapper=render();await flushPromises()
  expect(wrapper.text()).toContain('最近成功同步');expect(wrapper.text()).toContain('自动同步')
  expect(wrapper.find(`time[datetime="${new Date(previous).toISOString()}"]`).exists()).toBe(true)
  expect(wrapper.find(`time[datetime="${new Date(next).toISOString()}"]`).exists()).toBe(true)
  await wrapper.findAll('button').find(b=>b.text()==='同步')!.trigger('click');await flushPromises()
  expect(mocks.sync).toHaveBeenCalledWith(3,4)
  expect(wrapper.find(`time[datetime="${new Date(latest).toISOString()}"]`).exists()).toBe(true)
  expect(wrapper.find(`time[datetime="${new Date(previous).toISOString()}"]`).exists()).toBe(false)
  wrapper.unmount()
 })
 it('keeps the last successful time visible on failure and distinguishes a never-synced pool',async()=>{
  const previous='2026-09-28T01:30:00Z'
  const pool={id:3,node_id:7,name:'同步失败池',revision:4,entry_count:1,subscription_configured:true,last_sync_at:previous}
  const unsynced={id:4,node_id:7,name:'新订阅池',revision:1,entry_count:0,subscription_configured:true}
  mocks.list.mockResolvedValueOnce([pool,unsynced]).mockResolvedValueOnce([{...pool,last_sync_error:'订阅下载失败'},unsynced])
  mocks.sync.mockRejectedValueOnce(new Error('订阅下载失败'))
  const wrapper=render();await flushPromises()
  expect(wrapper.findAll('article')[1]!.text()).toContain('尚未同步成功')
  expect(wrapper.text()).not.toContain('下次自动同步')
  await wrapper.findAll('button').find(b=>b.text()==='同步')!.trigger('click');await flushPromises()
  expect(wrapper.findAll('article')[0]!.text()).toContain('最近同步失败：订阅下载失败')
  expect(wrapper.find(`time[datetime="${new Date(previous).toISOString()}"]`).exists()).toBe(true)
  wrapper.unmount()
 })

 it('references an independent pool and unlinks without deleting the shared source',async()=>{
  const wrapper=render();await flushPromises()
  mocks.list.mockResolvedValueOnce([{id:3,name:'现有池',nodes:[{id:7,name:'原服务器'}]},{id:8,name:'共享来源',nodes:[{id:9,name:'其他服务器'}]}])
  await wrapper.findAll('button').find(b=>b.text()==='引用已有池')!.trigger('click');await flushPromises()
  const picker=wrapper.findComponent(UiSelect)
  expect(picker.props('options')).toEqual([{value:8,label:'共享来源 · 其他服务器'}])
  picker.vm.$emit('update:modelValue',8);await flushPromises()
  await wrapper.findAll('button').find(b=>b.text()==='引用到此服务器')!.trigger('click');await flushPromises()
  expect(mocks.reference).toHaveBeenCalledWith(8,7,true)
  await wrapper.findAll('button').find(b=>b.text()==='取消引用')!.trigger('click');await flushPromises()
  expect(mocks.reference).toHaveBeenCalledWith(3,7,false)
  expect(mocks.remove).not.toHaveBeenCalled();wrapper.unmount()
 })
 it('loads the global catalog without requiring a server and keeps global deletion explicit',async()=>{
  const wrapper=render(0);await flushPromises()
  expect(mocks.list).toHaveBeenCalledWith(0)
  expect(wrapper.text()).not.toContain('取消引用')
  await wrapper.findAll('button').find(b=>b.text()==='删除')!.trigger('click');await flushPromises()
  expect(mocks.checkDelete).toHaveBeenCalledWith('proxy-pool',3)
  await wrapper.findAll('button').find(b=>b.text()==='确认删除')!.trigger('click');await flushPromises()
  expect(mocks.remove).toHaveBeenCalledWith(3);expect(mocks.reference).not.toHaveBeenCalled();wrapper.unmount()
 })
 it('closes the reference chooser when its server changes',async()=>{
  const wrapper=render();await flushPromises()
  let resolve!:(value:any)=>void;mocks.list.mockReturnValueOnce(new Promise(r=>{resolve=r}))
  await wrapper.findAll('button').find(b=>b.text()==='引用已有池')!.trigger('click')
  await wrapper.setProps({nodeId:8});resolve([{id:9,name:'delayed'}]);await flushPromises()
  expect(wrapper.text()).not.toContain('引用到此服务器')
  expect(mocks.reference).not.toHaveBeenCalled();wrapper.unmount()
 })

})
