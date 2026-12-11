import { useEffect, useState } from 'react';
import { apiClient } from '@/services/api/client';
import logo from './qoder-logo.png';
import qbot from './qbot.svg';
import styles from './QoderPanel.module.scss';

type Account = { auth_index: string; name: string; disabled: boolean };
type AccountList = { accounts: Account[] };
type CreditPool = { name: string; remain: number | null };
type Detail = {
  region: string;
  credits?: { packages: CreditPool[]; total_remain: number } | null;
  checkin: 'claimed' | 'claimable' | 'unavailable' | 'unknown';
  observed_at: string;
  errors?: string[];
};
type Result<T> = { key: string; data?: T; failed?: boolean };

const prettyNumber = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 });
const prettyTime = new Intl.DateTimeFormat('zh-CN', {
  month: 'numeric',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
});
const checkinLabels = {
  claimed: '本期已领取',
  claimable: '可前往领取',
  unavailable: '暂无可领取活动',
  unknown: '状态未知',
};

function formatCredits(value: number) {
  return value > 0 && value < 0.01 ? '<0.01' : prettyNumber.format(value);
}

function timestamp(value?: string) {
  const ms = Date.parse(value ?? '');
  return Number.isFinite(ms) ? prettyTime.format(ms) : '—';
}

function regionName(region?: string) {
  if (region === 'intl' || region === 'global') return '国际版';
  if (region === 'cn') return '国内版';
  return '';
}

export default function QoderPanel({ pluginID }: { pluginID: string }) {
  const [selected, setSelected] = useState('');
  const [revision, setRevision] = useState(0);
  const [inventory, setInventory] = useState<Result<AccountList>>();
  const [snapshot, setSnapshot] = useState<Result<Detail>>();
  const listKey = pluginID + '/' + revision;
  const list = inventory?.key === listKey ? inventory : undefined;
  const accounts = list?.data?.accounts ?? [];
  const account = accounts.find((item) => item.auth_index === selected) ?? accounts[0];
  const index = account?.auth_index;
  const detailKey = JSON.stringify([listKey, index]);
  const result = snapshot?.key === detailKey ? snapshot : undefined;
  const detail = result?.data;

  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      try {
        const data = await apiClient.get<AccountList>('/' + pluginID + '/accounts', {
          signal: controller.signal,
        });
        if (!Array.isArray(data.accounts)) throw new Error('Invalid account list');
        if (!controller.signal.aborted) setInventory({ key: listKey, data });
      } catch {
        if (!controller.signal.aborted) setInventory({ key: listKey, failed: true });
      }
    }
    void load();
    return () => controller.abort();
  }, [listKey, pluginID]);

  useEffect(() => {
    if (!index || account?.disabled) return;
    const controller = new AbortController();
    async function load() {
      try {
        const data = await apiClient.get<Detail>('/' + pluginID + '/account', {
          params: { auth_index: index },
          signal: controller.signal,
        });
        if (!controller.signal.aborted) setSnapshot({ key: detailKey, data });
      } catch {
        if (!controller.signal.aborted) setSnapshot({ key: detailKey, failed: true });
      }
    }
    void load();
    return () => controller.abort();
  }, [pluginID, detailKey, index, account?.disabled]);

  // Both regional campaigns open a new window at 10:00 UTC+8. Invalidate
  // yesterday's status even if the tab was asleep when the clock crossed it.
  useEffect(() => {
    const day = 24 * 60 * 60 * 1000;
    const openingUTC = 2 * 60 * 60 * 1000;
    const windowNumber = () => Math.floor((Date.now() - openingUTC) / day);
    let current = windowNumber();
    let timer: number;
    function refreshWindow() {
      const next = windowNumber();
      if (next !== current && document.visibilityState === 'visible') {
        current = next;
        setRevision((n) => n + 1);
      }
      window.clearTimeout(timer);
      timer = window.setTimeout(refreshWindow, (next + 1) * day + openingUTC - Date.now() + 100);
    }
    refreshWindow();
    document.addEventListener('visibilitychange', refreshWindow);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', refreshWindow);
    };
  }, []);

  const waiting = !list || (!!account && !account.disabled && !result);
  const credits = detail?.credits;
  const daily = detail ? (checkinLabels[detail.checkin] ?? checkinLabels.unknown) : '状态未知';
  return (
    <section className={styles.panel} aria-label="Qoder 账号工作台">
      <header className={styles.banner}>
        <div>
          <img className={styles.logo} src={logo} alt="Qoder" />
          <h1>账号工作台</h1>
        </div>
        <img src={qbot} alt="" className={styles.mascot} />
      </header>
      <div className={styles.workspace}>
        <aside aria-label="Qoder 账号" className={styles.sidebar}>
          <div className={styles.listHeading}>
            <h2>我的账号</h2>
            <span>{list?.data ? accounts.length : '—'}</span>
          </div>
          {accounts.map((item) => (
            <button
              type="button"
              key={item.auth_index}
              aria-pressed={item.auth_index === index}
              onClick={() => setSelected(item.auth_index)}
              className={styles.account}
            >
              <span>{item.name}</span>
              <small>{item.disabled ? '已停用' : '已接入'}</small>
            </button>
          ))}
          {!list && <p role="status">正在读取账号…</p>}
          {list?.failed && <p role="alert">账号列表读取失败，请刷新重试。</p>}
          {list?.data && !accounts.length && (
            <p>暂无账号。请在 CPAMP 的 OAuth 登录页添加 Qoder 账号。</p>
          )}
        </aside>
        <article className={styles.detail}>
          <div className={styles.top}>
            <div>
              <h2>{account?.name || '账号详情'}</h2>
              {detail && <small>{regionName(detail.region)}</small>}
            </div>
            <button
              type="button"
              className={styles.refresh}
              onClick={() => setRevision((n) => n + 1)}
            >
              刷新状态
            </button>
          </div>
          {account?.disabled ? (
            <p>此账号已停用。</p>
          ) : !account ? (
            <p>选择账号后查看额度和签到状态。</p>
          ) : (
            <div aria-busy={waiting}>
              {waiting && <p role="status">正在同步账号状态…</p>}
              {result?.failed && <p role="alert">账号详情读取失败，请刷新重试。</p>}
              {detail && (
                <>
                  <section className={styles.balance}>
                    <h3>账号可见额度</h3>
                    <div className={styles.total}>
                      {credits && Number.isFinite(credits.total_remain) ? (
                        <>
                          <strong>{formatCredits(credits.total_remain)}</strong>
                          <span>Credits</span>
                        </>
                      ) : (
                        <b>余额未知</b>
                      )}
                    </div>
                    {!!credits?.packages.length && (
                      <dl className={styles.pools}>
                        {credits.packages.map((pool, i) => (
                          <div key={i}>
                            <dt>{pool.name}</dt>
                            <dd>
                              {typeof pool.remain === 'number' && Number.isFinite(pool.remain)
                                ? formatCredits(pool.remain)
                                : '—'}
                            </dd>
                          </div>
                        ))}
                      </dl>
                    )}
                  </section>
                  <section className={styles.daily}>
                    <div>
                      <h3>每日签到</h3>
                      <strong>{daily}</strong>
                    </div>
                    <p>
                      {detail.checkin === 'claimed'
                        ? '当前活动窗口的签到已由上游确认。'
                        : detail.checkin === 'claimable'
                          ? '打开对应账号的 Qoder 客户端领取，再刷新此页。'
                          : '活动资格和领取状态以当前账号的 Qoder 客户端为准。'}
                    </p>
                    <a
                      className={styles.help}
                      href={
                        detail.region === 'cn'
                          ? 'https://docs.qoder.cn/events/100credits'
                          : 'https://docs.qoder.com/zh/events/100credits'
                      }
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      官方领取说明
                    </a>
                  </section>
                  <div className={styles.foot}>
                    <span>最近查询</span>
                    <time dateTime={detail.observed_at}>{timestamp(detail.observed_at)}</time>
                  </div>
                  {!!detail.errors?.length && (
                    <p role="status">部分状态暂时无法读取，可稍后刷新。</p>
                  )}
                </>
              )}
            </div>
          )}
        </article>
      </div>
    </section>
  );
}
