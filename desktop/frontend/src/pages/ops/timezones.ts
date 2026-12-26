// IANA 时区辅助：汇总常用与运行时支持时区列表，并提供本机 IANA 时区解析。

const CURATED_TIMEZONES: string[] = [
  'UTC',
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Taipei',
  'Asia/Tokyo',
  'Asia/Seoul',
  'Asia/Singapore',
  'Asia/Kolkata',
  'Asia/Dubai',
  'Europe/London',
  'Europe/Paris',
  'Europe/Berlin',
  'Europe/Amsterdam',
  'Europe/Zurich',
  'Europe/Stockholm',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Toronto',
  'America/Vancouver',
  'America/Sao_Paulo',
  'Australia/Sydney',
  'Australia/Melbourne',
  'Pacific/Auckland',
];

export function detectLocalTimezone(fallback = 'UTC'): string {
  try {
    const resolved = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (resolved && resolved !== 'Local') {
      return resolved;
    }
  } catch {
    // 某些受限运行环境不支持 Intl.DateTimeFormat 时区探测
  }
  return fallback && fallback !== 'Local' ? fallback : 'UTC';
}

let cachedBaseTimezones: string[] | null = null;

function getBaseTimezones(): string[] {
  if (cachedBaseTimezones !== null) {
    return cachedBaseTimezones;
  }
  const seen = new Set<string>();
  const base: string[] = [];

  const push = (tz?: string) => {
    const trimmed = tz?.trim();
    if (!trimmed || trimmed === 'Local' || seen.has(trimmed)) return;
    seen.add(trimmed);
    base.push(trimmed);
  };

  for (const tz of CURATED_TIMEZONES) {
    push(tz);
  }

  // 合并现代浏览器/WebView 内置完整 IANA 时区清单（仅计算并缓存一次）
  const intlAny = Intl as unknown as { supportedValuesOf?: (key: string) => string[] };
  if (typeof intlAny.supportedValuesOf === 'function') {
    try {
      for (const tz of intlAny.supportedValuesOf('timeZone')) {
        push(tz);
      }
    } catch {
      // ignore
    }
  }

  cachedBaseTimezones = base;
  return base;
}

export function listTimezones(extra: Array<string | undefined> = []): string[] {
  const seen = new Set<string>();
  const result: string[] = [];

  const push = (tz?: string) => {
    const trimmed = tz?.trim();
    if (!trimmed || trimmed === 'Local' || seen.has(trimmed)) return;
    seen.add(trimmed);
    result.push(trimmed);
  };

  for (const tz of extra) {
    push(tz);
  }
  // 始终返回新数组，避免调用方 push/sort 污染静态缓存
  for (const tz of getBaseTimezones()) {
    push(tz);
  }

  return result;
}
