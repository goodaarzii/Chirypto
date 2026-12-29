import { useEffect, useState } from 'react';
import { AuthRequestError } from './authErrors';
import { localSyntheticProviderID } from './api';
import { useAuth } from './useAuth';

const maxLiveAssets = 100;
const nonRetryableCloseCodes = new Set([1002, 1003, 1008, 1009]);
const subscriptionAckTimeoutMilliseconds = 10_000;
const retryableClientCloseCode = 4000;
const rejectedClientCloseCode = 4001;

export interface LiveQuoteUpdate {
  readonly assetId: string;
  readonly price: string;
  readonly providerId: string;
  readonly eventTime: string;
  readonly receivedAt: string;
  readonly processedAt: string;
  readonly isStale: boolean;
}

export interface LiveConnectionState {
  readonly status:
    'disabled' | 'connecting' | 'connected' | 'reconnecting' | 'error';
  readonly message: string;
  readonly subscribedAssets: number;
}

interface BrowserTicketResponse {
  readonly ticket: string;
  readonly expires_at: string;
}

interface UseRealtimeQuotesOptions {
  readonly assetIDs: readonly string[];
  readonly enabled: boolean;
  readonly onQuote: (quote: LiveQuoteUpdate) => void;
  readonly recoverSnapshot: () => Promise<unknown>;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isTimestamp(value: unknown): value is string {
  return (
    typeof value === 'string' &&
    value.length > 0 &&
    Number.isFinite(Date.parse(value))
  );
}

export function parseLiveQuoteUpdate(
  payload: string,
  subscribedAssetIDs: ReadonlySet<string>,
): LiveQuoteUpdate | null {
  let value: unknown;
  try {
    value = JSON.parse(payload);
  } catch {
    return null;
  }
  if (!isRecord(value) || value.type !== 'quote_update') return null;
  if (
    typeof value.asset_id !== 'string' ||
    !subscribedAssetIDs.has(value.asset_id) ||
    value.quote_currency !== 'USD' ||
    typeof value.price !== 'string' ||
    value.price.length > 128 ||
    !/^(0|[1-9][0-9]*)(\.[0-9]+)?$/.test(value.price) ||
    value.provider_id !== localSyntheticProviderID ||
    !isTimestamp(value.event_time) ||
    !value.event_time.endsWith('Z') ||
    !isTimestamp(value.received_at) ||
    !value.received_at.endsWith('Z') ||
    !isTimestamp(value.processed_at) ||
    !value.processed_at.endsWith('Z') ||
    typeof value.is_stale !== 'boolean'
  ) {
    return null;
  }
  return {
    assetId: value.asset_id,
    price: value.price,
    providerId: value.provider_id,
    eventTime: value.event_time,
    receivedAt: value.received_at,
    processedAt: value.processed_at,
    isStale: value.is_stale,
  };
}

export function reconnectDelayMilliseconds(
  attempt: number,
  retryAfterSeconds: number | null,
  random: () => number = Math.random,
): number {
  const exponent = Math.min(20, Math.max(0, Math.floor(attempt)));
  const maximum = Math.min(30_000, 1_000 * 2 ** exponent);
  if (retryAfterSeconds !== null) {
    return (
      Math.max(maximum, Math.max(0, retryAfterSeconds) * 1_000) +
      random() * 5_000
    );
  }
  return random() * maximum;
}

export function useRealtimeQuotes({
  assetIDs,
  enabled,
  onQuote,
  recoverSnapshot,
}: UseRealtimeQuotesOptions): LiveConnectionState {
  const { request, status: authStatus } = useAuth();
  const [connection, setConnection] = useState<LiveConnectionState>({
    status: 'disabled',
    message: 'Sign in to enable live quote updates.',
    subscribedAssets: 0,
  });
  const assetIDsKey = assetIDs.slice(0, maxLiveAssets).join(',');

  useEffect(() => {
    if (!enabled || authStatus !== 'authenticated' || assetIDsKey === '')
      return;
    let stopped = false;
    let socket: WebSocket | null = null;
    let reconnectTimer: number | null = null;
    let stableTimer: number | null = null;
    let subscriptionAckTimer: number | null = null;
    let attempt = 0;
    let connectionNumber = 0;
    let handshakeOpened = false;
    let stopReconnect = false;
    let subscribeRequestID = '';
    const subscribedAssetIDs = new Set(assetIDsKey.split(','));
    const assetList = [...subscribedAssetIDs];

    const clearTimers = () => {
      if (reconnectTimer !== null) window.clearTimeout(reconnectTimer);
      if (stableTimer !== null) window.clearTimeout(stableTimer);
      if (subscriptionAckTimer !== null)
        window.clearTimeout(subscriptionAckTimer);
      reconnectTimer = null;
      stableTimer = null;
      subscriptionAckTimer = null;
    };

    const scheduleReconnect = (retryAfterSeconds: number | null = null) => {
      if (stopped || reconnectTimer !== null) return;
      setConnection({
        status: 'reconnecting',
        message:
          'Live connection interrupted; fetching a fresh market snapshot before reconnecting.',
        subscribedAssets: 0,
      });
      const delay = reconnectDelayMilliseconds(attempt, retryAfterSeconds);
      attempt += 1;
      reconnectTimer = window.setTimeout(() => {
        reconnectTimer = null;
        void connect(true);
      }, delay);
    };

    const connect = async (recover: boolean) => {
      if (stopped) return;
      connectionNumber += 1;
      const currentConnection = connectionNumber;
      setConnection({
        status: recover ? 'reconnecting' : 'connecting',
        message: recover
          ? 'Recovering the market snapshot and live stream…'
          : 'Connecting to the live quote stream…',
        subscribedAssets: 0,
      });
      try {
        if (recover) await recoverSnapshot();
        if (stopped || currentConnection !== connectionNumber) return;
        const ticketResponse = await request<BrowserTicketResponse>(
          '/api/v1/me/realtime/ticket',
          { method: 'POST' },
        );
        if (
          !ticketResponse ||
          !ticketResponse.ticket ||
          !isTimestamp(ticketResponse.expires_at) ||
          Date.parse(ticketResponse.expires_at) <= Date.now()
        ) {
          throw new Error('Realtime ticket response was invalid or expired.');
        }
        if (stopped || currentConnection !== connectionNumber) return;
        const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        const socketURL = `${protocol}//${window.location.host}/ws`;
        handshakeOpened = false;
        socket = new WebSocket(socketURL, [
          'chirypto.v1',
          `chirypto-ticket.${ticketResponse.ticket}`,
        ]);

        socket.onopen = () => {
          if (stopped || !socket) return;
          handshakeOpened = true;
          subscribeRequestID = crypto.randomUUID();
          socket.send(
            JSON.stringify({
              type: 'subscribe',
              request_id: subscribeRequestID,
              asset_ids: assetList,
              quote_currency: 'USD',
            }),
          );
          subscriptionAckTimer = window.setTimeout(() => {
            subscriptionAckTimer = null;
            if (!stopped && socket?.readyState === WebSocket.OPEN) {
              socket.close(
                retryableClientCloseCode,
                'subscription acknowledgement timeout',
              );
            }
          }, subscriptionAckTimeoutMilliseconds);
          if (stableTimer !== null) window.clearTimeout(stableTimer);
          stableTimer = window.setTimeout(() => {
            attempt = 0;
            stableTimer = null;
          }, 60_000);
        };

        socket.onmessage = (event: MessageEvent<string>) => {
          if (typeof event.data !== 'string') return;
          let message: unknown;
          try {
            message = JSON.parse(event.data);
          } catch {
            return;
          }
          if (!isRecord(message)) return;
          if (
            message.type === 'subscribed' &&
            message.request_id === subscribeRequestID &&
            typeof message.subscription_id === 'string' &&
            Array.isArray(message.asset_ids) &&
            message.asset_ids.length === assetList.length &&
            message.asset_ids.every((assetID) =>
              subscribedAssetIDs.has(String(assetID)),
            ) &&
            message.quote_currency === 'USD'
          ) {
            if (subscriptionAckTimer !== null) {
              window.clearTimeout(subscriptionAckTimer);
              subscriptionAckTimer = null;
            }
            setConnection({
              status: 'connected',
              message: 'Live synthetic quote stream connected.',
              subscribedAssets: assetList.length,
            });
            return;
          }
          if (message.type === 'error') {
            const code = typeof message.code === 'string' ? message.code : '';
            if (
              code === 'MARKET_DATA_UNAVAILABLE' ||
              code === 'RATE_LIMIT_UNAVAILABLE' ||
              code === 'INTERNAL_ERROR'
            ) {
              if (socket)
                socket.close(
                  retryableClientCloseCode,
                  'temporary service failure',
                );
              return;
            }
            setConnection({
              status: 'error',
              message:
                'The live quote stream rejected a request. Reconnect after reviewing the session or subscription.',
              subscribedAssets: 0,
            });
            stopReconnect = true;
            if (socket)
              socket.close(rejectedClientCloseCode, 'subscription rejected');
            return;
          }
          const quote = parseLiveQuoteUpdate(event.data, subscribedAssetIDs);
          if (quote) onQuote(quote);
        };

        socket.onerror = () => socket?.close();
        socket.onclose = (event: CloseEvent) => {
          if (stopped) return;
          socket = null;
          if (subscriptionAckTimer !== null)
            window.clearTimeout(subscriptionAckTimer);
          subscriptionAckTimer = null;
          if (stableTimer !== null) window.clearTimeout(stableTimer);
          stableTimer = null;
          if (nonRetryableCloseCodes.has(event.code)) {
            setConnection({
              status: 'error',
              message:
                'The server closed the stream for a protocol or policy violation; automatic retries are stopped.',
              subscribedAssets: 0,
            });
            return;
          }
          if (stopReconnect) return;
          scheduleReconnect(handshakeOpened ? null : 60);
        };
      } catch (error) {
        if (stopped || currentConnection !== connectionNumber) return;
        if (error instanceof AuthRequestError && error.status === 403) {
          setConnection({
            status: 'error',
            message:
              'This browser origin is not allowed to use the live stream.',
            subscribedAssets: 0,
          });
          return;
        }
        scheduleReconnect(
          error instanceof AuthRequestError && error.status === 429
            ? error.retryAfterSeconds
            : null,
        );
      }
    };

    void Promise.resolve().then(() => connect(false));
    return () => {
      stopped = true;
      connectionNumber += 1;
      clearTimers();
      if (socket && socket.readyState < WebSocket.CLOSING) {
        socket.close(1000, 'client cleanup');
      }
      socket = null;
    };
  }, [assetIDsKey, authStatus, enabled, onQuote, recoverSnapshot, request]);

  if (!enabled) {
    return {
      status: 'disabled',
      message: 'Live quote updates are unavailable until market data loads.',
      subscribedAssets: 0,
    };
  }
  if (authStatus !== 'authenticated') {
    return {
      status: 'disabled',
      message:
        'Sign in to enable live quote updates; the public market view remains available.',
      subscribedAssets: 0,
    };
  }
  return connection;
}
