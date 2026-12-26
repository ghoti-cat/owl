import { useMemo, useState } from 'react';
import type { Camera } from '../api/types';

export function useCameraFilter(cameras: Camera[] | null) {
  const [filter, setFilter] = useState('');
  const query = filter.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!cameras || !query) return cameras ?? [];
    return cameras.filter(
      (cam) =>
        cam.name.toLowerCase().includes(query) ||
        cam.slug.toLowerCase().includes(query) ||
        cam.protocol.toLowerCase().includes(query),
    );
  }, [cameras, query]);
  return { filter, setFilter, matches, filtering: Boolean(query) };
}
