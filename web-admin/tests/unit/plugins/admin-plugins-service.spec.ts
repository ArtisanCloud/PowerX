import { flushPromises, mount } from '@vue/test-utils';
import { onMounted, ref } from 'vue';
import SwitchVersionModal from '~/components/plugins/SwitchVersionModal.vue';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useAdminPluginsService } from '~/composables/api/services/adminPluginsService';
import { installErrorMessage, installErrorStatus, uncertainInstallError } from '~/utils/plugin-install-recovery';

const get = vi.hoisted(() => vi.fn());
vi.mock('~/composables/api/index', () => ({ useApiClient: () => ({ get }) }));

describe('插件管理接口的返回格式', () => {
  const id = 'com.artisan.cloud.base';
  const entries = [{ id, version: '0.1.9', purchase_required: true, tenantEnabled: false }];
  const api = useAdminPluginsService();
  beforeEach(() => { get.mockReset(); });

  it.each([
    { response: entries },
    { response: { data: entries } },
    { response: { data: { items: entries } } },
    { response: { list: entries } },
  ])('保留市场付费标记和租户启用状态 %#', async ({ response }) => {
    get.mockResolvedValueOnce(response);
    expect(await api.getMarketplace()).toEqual(entries);
  });

  it('兼容系统插件列表和租户实例分页', async () => {
    const tenant = { plugin_id: id, tenant_uuid: 'tenant-b', enabled: true };
    get.mockResolvedValueOnce({ data: { plugins: entries } })
      .mockResolvedValueOnce({ data: { items: [tenant] } });
    expect(await api.list()).toEqual(entries);
    expect(await api.getTenantConfig(id)).toEqual(tenant);
  });

  it('无有效列表时返回空数组', async () => {
    get.mockResolvedValueOnce({ data: null }).mockResolvedValueOnce({ items: 'invalid' });
    expect(await api.getMarketplace()).toEqual([]);
    expect(await api.listInstallationTasks()).toEqual([]);
  });

  it('恢复安装时接受直接返回的任务和带 data 的分页结果', async () => {
    const task = { task_id: 'job-1', plugin_id: id, status: 'running' };
    get.mockResolvedValueOnce([task]).mockResolvedValueOnce({ data: { items: [task] } });
    expect(await api.listInstallationTasks()).toEqual([task]);
    expect(await api.listInstallationTasks()).toEqual([task]);
  });

  it('拒绝其他插件的安装状态', async () => {
    get.mockResolvedValueOnce({ data: { plugin_id: 'other', installation: { ready: true } } });
    await expect(api.inspectInstallation(id)).rejects.toThrow('PLUGIN_INSTALL_STATE_INVALID');
  });
});

describe('安装请求失败后的状态核对', () => {
  it('保留拒绝原因与 HTTP 状态', () => {
    const error = { response: { status: 403 }, message: '租户未授权' };
    expect(installErrorStatus(error)).toBe(403);
    expect(installErrorMessage(error)).toBe('租户未授权');
    expect(uncertainInstallError(error)).toBe(false);
  });

  it('区分请求状态和底层异常，避免误判安装已终止', () => {
    expect(installErrorStatus({ cause: { status: 400 } })).toBe(0);
    expect(uncertainInstallError({ cause: { status: 503 } })).toBe(true);
    expect(uncertainInstallError({ statusCode: '502' })).toBe(true);
    expect(uncertainInstallError({ cause: { name: 'TimeoutError' } })).toBe(true);
    expect(uncertainInstallError(new Error('Network Error'))).toBe(true);
  });

  it('异常对象缺失时保留默认提示', () => {
    expect(installErrorMessage({ message: 42 })).toBe('');
    expect(installErrorStatus(null)).toBe(0);
    expect(uncertainInstallError(undefined)).toBe(false);
  });
});

describe('插件版本切换', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('从服务端版本列表读取版本号，保留当前版本并确认用户选择', async () => {
    vi.stubGlobal('ref', ref);
    vi.stubGlobal('onMounted', onMounted);
    get.mockResolvedValueOnce({ data: { releases: ['0.1.8', { version: '0.1.9' }] } });
    const wrapper = mount(SwitchVersionModal, {
      props: { pluginId: 'com.artisan.cloud.base', currentVersion: '0.1.8' },
      global: { stubs: {
        UModal: { template: '<section><slot name="content"/></section>' },
        UCard: { template: '<div><slot/><slot name="footer"/></div>' },
        UButton: { template: '<button><slot/></button>' },
        USelect: { name: 'USelect', props: ['items', 'modelValue'], template: '<div/>' },
        USwitch: true,
        UInput: true,
      } },
    });
    try {
      await flushPromises();
      const select = wrapper.getComponent({ name: 'USelect' });
      expect(select.props('items')).toEqual(['0.1.8', '0.1.9']);
      expect(select.props('modelValue')).toBe('0.1.8');
      select.vm.$emit('update:modelValue', '0.1.9');
      await wrapper.get('button:last-child').trigger('click');
      expect(wrapper.emitted('close')).toEqual([['0.1.9']]);
    } finally {
      wrapper.unmount();
    }
  });
});
