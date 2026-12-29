import { useCallback, useEffect, useRef, useState } from 'react';
import type { DisplayID, InputProtocol } from '../../types/api';
import {
  mapInputValueBetweenProtocols,
  parseInputValue,
  type QuickPortPreset,
} from '../core/format';

const DEFAULT_PROTOCOL: InputProtocol = 'vcp';
const DEFAULT_VALUE = '15';

export interface ParsedPortInputs {
  protocol: InputProtocol;
  vcpCode: number;
  value: number;
  name: string;
}

export function useDisplayPortForm(
  selectedDisplayId: DisplayID | undefined,
  t: (k: string, fb?: string) => string,
) {
  // 快捷添加输入端口表单状态（后端强约束 vcp=0x60、lg_input_alt=0）
  const [portName, setPortName] = useState('');
  const [portProtocol, setPortProtocol] = useState<InputProtocol>(DEFAULT_PROTOCOL);
  const [portValue, setPortValue] = useState(DEFAULT_VALUE);
  const [portFormError, setPortFormError] = useState('');
  // 记录表单干净基准（保存成功后保留当前协议/值以便连续录入，同时将脏态归零）
  const [baseline, setBaseline] = useState<{ protocol: InputProtocol; value: string }>({
    protocol: DEFAULT_PROTOCOL,
    value: DEFAULT_VALUE,
  });

  const resetPortForm = useCallback(() => {
    setPortName('');
    setPortProtocol(DEFAULT_PROTOCOL);
    setPortValue(DEFAULT_VALUE);
    setBaseline({ protocol: DEFAULT_PROTOCOL, value: DEFAULT_VALUE });
    setPortFormError('');
  }, []);

  const markFormSaved = useCallback(() => {
    setPortName('');
    setPortFormError('');
    setBaseline({ protocol: portProtocol, value: portValue.trim() });
  }, [portProtocol, portValue]);

  // 切换选中显示器（含切向未纳管候选变为 undefined）时重置未提交端口草稿，避免跨屏误保存或幽灵脏态残留
  const prevDisplayIdRef = useRef<DisplayID | undefined>(selectedDisplayId);
  useEffect(() => {
    if (prevDisplayIdRef.current !== selectedDisplayId) {
      prevDisplayIdRef.current = selectedDisplayId;
      resetPortForm();
    }
  }, [selectedDisplayId, resetPortForm]);

  const applyPresetChip = useCallback((preset: QuickPortPreset) => {
    setPortProtocol(preset.protocol);
    setPortValue(String(preset.value));
    setPortName(preset.label.replace(/\s*\(\d+\)$/, ''));
    setPortFormError('');
  }, []);

  const handleProtocolChange = useCallback(
    (next: InputProtocol) => {
      if (next === portProtocol) return;
      const parsed = parseInputValue(portValue);
      if (parsed !== null) {
        const mapped = mapInputValueBetweenProtocols(parsed, portProtocol, next);
        if (mapped !== null) {
          setPortValue(String(mapped));
        }
      } else if (!portValue.trim()) {
        setPortValue(next === 'lg_input_alt' ? '208' : DEFAULT_VALUE);
      }
      setPortProtocol(next);
      setPortFormError('');
    },
    [portProtocol, portValue],
  );

  const parseFormPortInputs = useCallback((): ParsedPortInputs | null => {
    setPortFormError('');
    const parsedVal = parseInputValue(portValue);
    if (parsedVal === null) {
      setPortFormError(
        t(
          'devices.error.input_value',
          'The input value must be an integer from 1 to 65535, in decimal or 0x hexadecimal.',
        ),
      );
      return null;
    }
    return {
      protocol: portProtocol,
      vcpCode: portProtocol === 'lg_input_alt' ? 0 : 0x60,
      value: parsedVal,
      name: portName.trim(),
    };
  }, [portName, portProtocol, portValue, t]);

  const isFormDirty =
    portName.trim() !== '' ||
    portProtocol !== baseline.protocol ||
    portValue.trim() !== baseline.value;

  return {
    portName,
    setPortName,
    portProtocol,
    portValue,
    setPortValue,
    portFormError,
    setPortFormError,
    isFormDirty,
    resetPortForm,
    markFormSaved,
    applyPresetChip,
    handleProtocolChange,
    parseFormPortInputs,
  };
}
