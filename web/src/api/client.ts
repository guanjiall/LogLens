// LogLens 后端 HTTP API 客户端封装（浏览器仅与 LogLens 后端通信，绝不直连 VictoriaLogs）

import type {
  APIErrorPayload,
  FacetsRequest,
  FacetsResponse,
  HealthResponse,
  HistogramRequest,
  HistogramResponse,
  MethodRankingRequest,
  MethodRankingResponse,
  SearchRequest,
  SearchResponse,
} from '../types/api.ts';

// 统一封装后端 HTTP 接口错误，便于界面按状态码展示明确提示
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly detail: string;

  constructor(status: number, code: string, detail: string) {
    super(formatUserFriendlyError(status, code, detail));
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

// 根据 HTTP 状态码与后端错误码生成清晰的中文诊断文案
export function formatUserFriendlyError(status: number, code: string, detail: string): string {
  const suffix = detail ? `（${detail}）` : '';
  switch (status) {
    case 400:
      return `筛选参数无效${suffix}`;
    case 429:
      return `查询并发已达上限，请稍后重试${suffix}`;
    case 503:
      return `VictoriaLogs 服务当前不可用，请检查后端连接状态${suffix}`;
    case 504:
      return `日志查询超时，请缩小时间范围或补充筛选条件后重试${suffix}`;
    default:
      if (status >= 500) {
        return `后端服务内部错误（HTTP ${status}${code ? ` / ${code}` : ''}）${suffix}`;
      }
      return `请求失败（HTTP ${status}）${suffix}`;
  }
}

// 判断是否为取消请求导致的异常
export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError';
}

// 解析错误响应体并抛出 ApiError
async function parseErrorResponse(res: Response): Promise<never> {
  let code = '';
  let detail = '';
  try {
    const body = (await res.json()) as Partial<APIErrorPayload>;
    if (typeof body.code === 'string') {
      code = body.code;
    }
    if (typeof body.error === 'string') {
      detail = body.error;
    }
  } catch {
    // 响应体非 JSON 时回退到状态文本
    detail = res.statusText || '';
  }
  throw new ApiError(res.status, code, detail);
}

// 发送 JSON POST 请求到 LogLens 后端接口
async function postJSON<TReq, TRes>(
  path: string,
  payload: TReq,
  signal?: AbortSignal,
): Promise<TRes> {
  const res = await fetch(path, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json',
    },
    body: JSON.stringify(payload),
    signal,
  });

  if (!res.ok) {
    return parseErrorResponse(res);
  }
  return (await res.json()) as TRes;
}

// 查询后端健康状态与运行环境（GET /api/health）
export async function fetchHealth(signal?: AbortSignal): Promise<HealthResponse> {
  const res = await fetch('/api/health', {
    method: 'GET',
    headers: { Accept: 'application/json' },
    signal,
  });
  if (!res.ok) {
    return parseErrorResponse(res);
  }
  return (await res.json()) as HealthResponse;
}

// 查询联动分面下拉候选项（POST /api/search/facets）
export function fetchFacets(
  payload: FacetsRequest,
  signal?: AbortSignal,
): Promise<FacetsResponse> {
  return postJSON<FacetsRequest, FacetsResponse>('/api/search/facets', payload, signal);
}

// 查询概览指标与按严重级别堆叠的时间分布直方图（POST /api/search/histogram）
export function fetchHistogram(
  payload: HistogramRequest,
  signal?: AbortSignal,
): Promise<HistogramResponse> {
  return postJSON<HistogramRequest, HistogramResponse>('/api/search/histogram', payload, signal);
}

// 查询方法错误排行（POST /api/methods/ranking）
export function fetchMethodRanking(
  payload: MethodRankingRequest,
  signal?: AbortSignal,
): Promise<MethodRankingResponse> {
  return postJSON<MethodRankingRequest, MethodRankingResponse>(
    '/api/methods/ranking',
    payload,
    signal,
  );
}

// 查询日志列表（POST /api/search）
export function fetchLogs(
  payload: SearchRequest,
  signal?: AbortSignal,
): Promise<SearchResponse> {
  return postJSON<SearchRequest, SearchResponse>('/api/search', payload, signal);
}
