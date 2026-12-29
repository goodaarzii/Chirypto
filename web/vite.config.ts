import { defineConfig, loadEnv } from 'vite';
import react from '@vitejs/plugin-react';

const baseSecurityHeaders = {
  'X-Content-Type-Options': 'nosniff',
  'X-Frame-Options': 'DENY',
  'Referrer-Policy': 'strict-origin-when-cross-origin',
  'Permissions-Policy': 'camera=(), microphone=(), geolocation=()',
  'Cross-Origin-Opener-Policy': 'same-origin',
};

const apiProxy = (target: string) => ({
  '/api': {
    target,
    changeOrigin: true,
  },
  '/ws': {
    target: target.replace(/^http/, 'ws'),
    changeOrigin: true,
    ws: true,
  },
});

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, '.', 'VITE_');
  const apiTarget = env.VITE_API_PROXY_TARGET ?? 'http://127.0.0.1:8080';
  const realtimeTarget =
    env.VITE_REALTIME_PROXY_TARGET ?? 'http://127.0.0.1:8082';
  const csp = [
    "default-src 'self'",
    "base-uri 'self'",
    "object-src 'none'",
    "frame-ancestors 'none'",
    "form-action 'self'",
    "connect-src 'self' ws: wss:",
    "img-src 'self' data:",
    "style-src 'self'",
    "font-src 'self'",
    "script-src 'self'",
  ].join('; ');
  return {
    plugins: [react()],
    server: {
      headers: baseSecurityHeaders,
      proxy: {
        ...apiProxy(apiTarget),
        '/ws': {
          target: realtimeTarget.replace(/^http/, 'ws'),
          changeOrigin: true,
          ws: true,
        },
      },
    },
    preview: {
      headers: { ...baseSecurityHeaders, 'Content-Security-Policy': csp },
      proxy: {
        ...apiProxy(apiTarget),
        '/ws': {
          target: realtimeTarget.replace(/^http/, 'ws'),
          changeOrigin: true,
          ws: true,
        },
      },
    },
  };
});
