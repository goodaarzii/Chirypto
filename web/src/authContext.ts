import { createContext } from 'react';

export type AuthStatus = 'loading' | 'anonymous' | 'authenticated' | 'error';

export interface AuthContextValue {
  readonly status: AuthStatus;
  readonly userId: string | null;
  readonly email: string | null;
  readonly error: string | null;
  readonly signIn: (email: string, password: string) => Promise<void>;
  readonly register: (email: string, password: string) => Promise<void>;
  readonly retrySession: () => Promise<void>;
  readonly signOut: () => Promise<void>;
  readonly request: <T>(path: string, init?: RequestInit) => Promise<T | null>;
}

export const AuthContext = createContext<AuthContextValue | null>(null);
