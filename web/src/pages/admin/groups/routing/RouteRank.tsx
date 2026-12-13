import { ChevronDown, ChevronUp } from 'lucide-react';
import type { RouteLayer } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';
import { canStep } from './routeOrder';

export function RouteRank({ layers, index, label, disabled, onStep }: {
  layers: RouteLayer[];
  index: number;
  label: string;
  disabled: boolean;
  onStep: (delta: -1 | 1) => void;
}) {
  function arrow(delta: -1 | 1) {
    const target = index + delta;
    const Icon = delta < 0 ? ChevronUp : ChevronDown;
    const allowed = canStep(layers, index, delta);
    const action = delta < 0 ? '减小顺位' : '增加顺位';
    let title: string;
    if (!allowed) title = layers[target] ? '目标顺位已满' : delta < 0 ? '已是第一顺位' : '已是最后顺位';
    else if (!layers[target]) title = `拆为顺位 ${target + 1}`;
    else if (layers[index]!.routes.length === 1) title = `与顺位 ${target + 1} 合并，后续顺位自动前移`;
    else title = `加入顺位 ${target + 1}`;
    return <button type="button" disabled={disabled || !allowed} aria-label={`${action}：${label}`} title={title}
      onClick={() => onStep(delta)}>
      <Icon size={14} aria-hidden="true" />
    </button>;
  }
  return <td className={styles.routeRank} aria-label={`顺位 ${index + 1}：${label}`}>
    <div className={styles.rankControls}>
      <span>{index + 1}</span>{arrow(-1)}{arrow(1)}
    </div>
  </td>;
}
