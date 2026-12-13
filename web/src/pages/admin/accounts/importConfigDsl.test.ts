import { describe, expect, it } from 'vitest';
import {
  createImportRule,
  parseImportConfigDSL,
  serializeImportConfigDSL,
} from './importConfigDsl';
import { ACCOUNT_IMPORT_DSL_EXAMPLE } from './ImportConfigModal';

describe('importConfigDsl', () => {
  it('uses only account properties for new and example rules', () => {
    for (const rule of [createImportRule(1), ...parseImportConfigDSL(ACCOUNT_IMPORT_DSL_EXAMPLE).rules]) {
      expect(rule.set).not.toHaveProperty('priority');
      expect(rule.set).not.toHaveProperty('scheduling_weight');
    }
  });

  it('round trips capacity and group assignments', () => {
    const raw = JSON.stringify({
      version: 1,
      rules: [
        {
          name: 'plus',
          enabled: true,
          when: [{ field: 'credentials.plan_type', op: 'in', values: ['plus'] }],
          set: {
            max_concurrency: 20,
            group_ids: [2],
            proxy_id: 7,
            proxy_slot: 'random',
            model_downgrade_threshold: 0.85,
          },
        },
      ],
    });
    const parsed = parseImportConfigDSL(raw);
    expect(parseImportConfigDSL(serializeImportConfigDSL(parsed))).toEqual(parsed);
    expect(parsed.rules[0]?.set).toEqual({
      max_concurrency: 20,
      group_ids: [2],
      proxy_id: 7,
      proxy_slot: 'random',
      model_downgrade_threshold: 0.85,
    });
  });

  it('only accepts one priority per bound group and validates sequence limits', () => {
    const parse = (entries: unknown[]) => parseImportConfigDSL(JSON.stringify({
      version: 1, rules: [{ name: 'groups', when: [], set: { group_ids: [3, 7], group_priorities: entries, model_downgrade_threshold: 0 } }],
    }));
    const fixed = { group_id: 3, mode: 'fixed', value: -1 };
    const sequence = { group_id: 7, mode: 'sequence', initial: 10, step: -2, group_size: 3, min: 0, max: 100 };
    const parsed = parse([fixed, sequence]);
    expect(parseImportConfigDSL(serializeImportConfigDSL(parsed)).rules[0]?.set.group_priorities).toEqual([fixed, sequence]);
    for (const invalid of [[fixed, fixed], [{ ...fixed, group_id: 8 }], [{ ...fixed, value: 100000 }], [{ ...fixed, step: 2 }],
      [{ ...sequence, step: 0 }], [{ ...sequence, min: 11 }], [{ ...sequence, group_size: 0 }]]) {
      expect(() => parse(invalid)).toThrow(/group_priorities/);
    }
  });

  it('rejects missing or invalid thresholds', () => {
    for (const threshold of [undefined, null, '0.5']) {
      expect(() => parseImportConfigDSL(JSON.stringify({
        version: 1,
        rules: [{ name: 'bad threshold', when: [], set: { model_downgrade_threshold: threshold } }],
      }))).toThrow(/model_downgrade_threshold/);
    }
  });

  it('rejects removed assignment enabled fields', () => {
    for (const field of [
      'max_concurrency_enabled',
      'priority',
      'scheduling_weight',
      'priority_enabled',
      'group_ids_enabled',
      'model_downgrade_threshold_enabled',
    ]) {
      expect(() => parseImportConfigDSL(JSON.stringify({
        version: 1,
        rules: [{
          name: 'legacy',
          when: [],
          set: { model_downgrade_threshold: 0, [field]: true },
        }],
      }))).toThrow(new RegExp(field));
    }
  });
});
