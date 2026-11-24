import { createContext, useContext } from 'react';

export interface Confirmation {
  title: string;
  message: string;
  confirmLabel?: string;
  cancelLabel?: string;
  variant?: 'primary' | 'danger';
  onConfirm: () => void;
}

export const RoutingConfirmationContext = createContext<(request: Confirmation) => void>(() => {
  throw new Error('Routing confirmation provider is missing');
});

export function useRoutingConfirmation() {
  return useContext(RoutingConfirmationContext);
}
