import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient } from '@/services/api/client';
import QoderPanel from './QoderPanel';

vi.mock('@/services/api/client', () => ({ apiClient: { get: vi.fn() } }));

const reactGlobal = globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean };
reactGlobal.IS_REACT_ACT_ENVIRONMENT = true;

const inventory = {
  accounts: [
    { name: 'First account', auth_index: 'first', disabled: false },
    { name: 'Second account', auth_index: 'second', disabled: false },
    { name: 'Disabled account', auth_index: 'disabled', disabled: true },
  ],
};

const get = vi.mocked(apiClient.get);
let renderer: ReactTestRenderer;

const text = (node: ReactTestInstance): string =>
  node.children.map((child) => (typeof child === 'string' ? child : text(child))).join('');

async function mount() {
  await act(async () => {
    renderer = create(<QoderPanel pluginID="qoder" />);
  });
}

async function selectAccount(index: number) {
  await act(async () => {
    renderer.root.findByType('aside').findAllByType('button')[index].props.onClick();
  });
}

beforeEach(() => {
  vi.stubGlobal('window', globalThis);
  vi.stubGlobal('document', Object.assign(new EventTarget(), { visibilityState: 'visible' }));
});

afterEach(async () => {
  if (renderer) await act(async () => renderer.unmount());
  get.mockReset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('Qoder account panel', () => {
  it('ignores a late completion from the previous account and preserves a verified zero', async () => {
    let resolveFirst!: (value: unknown) => void;
    const first = new Promise((resolve) => { resolveFirst = resolve; });
    get.mockResolvedValueOnce(inventory).mockReturnValueOnce(first).mockResolvedValueOnce({
      region: 'cn',
      checkin: 'unknown',
      credits: { total_remain: 0, packages: [] },
    });
    await mount();
    await selectAccount(1);
    const detail = renderer.root.findByType('article');
    expect(text(detail)).toContain('Second account');
    expect(text(detail)).toContain('0Credits');
    await act(async () => resolveFirst({
      region: 'intl', checkin: 'claimed', credits: { total_remain: 998, packages: [] },
    }));
    expect(text(detail)).toContain('0Credits');
    expect(text(detail)).not.toContain('998');
    expect(text(detail)).not.toContain('本期已领取');
    expect(get.mock.calls.map(([path, config]) => [path, config?.params?.auth_index])).toEqual([
      ['/qoder/accounts', undefined],
      ['/qoder/account', 'first'],
      ['/qoder/account', 'second'],
    ]);
  });

  it('labels missing observations as unknown and skips disabled accounts', async () => {
    get.mockResolvedValueOnce(inventory).mockResolvedValueOnce({
      region: 'intl', checkin: 'unknown', errors: ['quota unavailable'],
    });
    await mount();
    const detail = renderer.root.findByType('article');
    expect(text(detail)).toContain('余额未知');
    expect(text(detail)).toContain('状态未知');
    expect(text(detail)).not.toContain('本期已领取');
    await selectAccount(2);
    expect(text(detail)).toContain('此账号已停用');
    expect(get).toHaveBeenCalledTimes(2);
  });

  it('displays a positive sub-cent credit balance in both the total and pool', async () => {
    get.mockResolvedValueOnce(inventory).mockResolvedValueOnce({
      region: 'intl', checkin: 'unknown',
      credits: { total_remain: 0.001, packages: [{ name: '套餐额度', remain: 0.001 }] },
    });
    await mount();
    const detail = renderer.root.findByType('article');
    expect(text(detail)).toContain('<0.01Credits');
    expect(text(detail.findByType('dd'))).toBe('<0.01');
  });

  it.each(['visible', 'hidden'])('refreshes the claim window after 10:00 UTC+8 (%s)', async (visibility) => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-10T01:59:59.950Z'));
    Object.assign(document, { visibilityState: visibility });
    get.mockResolvedValueOnce(inventory).mockResolvedValueOnce({region: 'intl', checkin: 'claimed'})
      .mockResolvedValueOnce(inventory).mockResolvedValueOnce({region: 'intl', checkin: 'claimable'});
    await mount();
    const detail = renderer.root.findByType('article');
    expect(text(detail)).toContain('本期已领取');
    await act(async () => { await vi.advanceTimersByTimeAsync(200); });
    if (visibility === 'hidden') {
      expect(get).toHaveBeenCalledTimes(2);
      Object.assign(document, { visibilityState: 'visible' });
      await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
    }
    expect(get.mock.calls.map(([path]) => path)).toEqual([
      '/qoder/accounts', '/qoder/account', '/qoder/accounts', '/qoder/account',
    ]);
    expect(text(detail)).toContain('可前往领取');
    expect(text(detail)).not.toContain('本期已领取');
  });
});
