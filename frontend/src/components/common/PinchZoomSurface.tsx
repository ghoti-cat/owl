import { useCallback, useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react';
import Box from '@mui/material/Box';
import Chip from '@mui/material/Chip';
import ZoomOutMapIcon from '@mui/icons-material/ZoomOutMap';
import { useI18n } from '../../i18n/context';

interface PinchZoomSurfaceProps {
  children: ReactNode;
  disabled?: boolean;
  onUnzoomedDoubleClick?: () => void;
}

interface ZoomTransform {
  scale: number;
  x: number;
  y: number;
}

interface Point {
  x: number;
  y: number;
}

const MIN_SCALE = 1;
const MAX_SCALE = 4;
const ZOOM_EPSILON = 1.01;
const IDENTITY_TRANSFORM: ZoomTransform = { scale: 1, x: 0, y: 0 };

function clampScale(value: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, value));
}

function clampOffset(value: number, extent: number, scale: number): number {
  if (scale <= MIN_SCALE || extent <= 0) return 0;
  const maxOffset = ((scale - 1) * extent) / 2;
  return Math.min(maxOffset, Math.max(-maxOffset, value));
}

function clampTransform(next: ZoomTransform, rect: DOMRect | null): ZoomTransform {
  const scale = clampScale(next.scale);
  if (scale <= ZOOM_EPSILON) {
    return IDENTITY_TRANSFORM;
  }
  const width = rect?.width ?? 0;
  const height = rect?.height ?? 0;
  return {
    scale,
    x: clampOffset(next.x, width, scale),
    y: clampOffset(next.y, height, scale),
  };
}

function pointerDistance(a: Point, b: Point): number {
  return Math.hypot(a.x - b.x, a.y - b.y);
}

export function PinchZoomSurface({
  children,
  disabled = false,
  onUnzoomedDoubleClick,
}: PinchZoomSurfaceProps) {
  const { t } = useI18n();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const pointersRef = useRef<Map<number, Point>>(new Map());
  const pinchStartRef = useRef<{ dist: number; scale: number } | null>(null);
  const panStartRef = useRef<{
    pointerId: number;
    x: number;
    y: number;
    tx: number;
    ty: number;
  } | null>(null);
  const [transform, setTransform] = useState<ZoomTransform>(IDENTITY_TRANSFORM);
  const transformRef = useRef(transform);
  transformRef.current = transform;

  const isZoomed = transform.scale > ZOOM_EPSILON;

  const resetZoom = useCallback(() => {
    setTransform(IDENTITY_TRANSFORM);
    pinchStartRef.current = null;
    panStartRef.current = null;
  }, []);

  useEffect(() => {
    if (disabled && isZoomed) {
      resetZoom();
    }
  }, [disabled, isZoomed, resetZoom]);

  useEffect(() => {
    const el = containerRef.current;
    if (!el || disabled) return undefined;

    const onWheel = (e: WheelEvent) => {
      if (!e.ctrlKey) return;
      e.preventDefault();
      const factor = Math.exp(-e.deltaY * 0.004);
      const rect = el.getBoundingClientRect();
      setTransform((prev) => clampTransform({ ...prev, scale: prev.scale * factor }, rect));
    };

    el.addEventListener('wheel', onWheel, { passive: false });
    return () => {
      el.removeEventListener('wheel', onWheel);
    };
  }, [disabled]);

  const startPinchFromActive = () => {
    const pts = Array.from(pointersRef.current.values());
    if (pts.length < 2 || !pts[0] || !pts[1]) return;
    const dist = pointerDistance(pts[0], pts[1]);
    if (dist > 0) {
      pinchStartRef.current = { dist, scale: transformRef.current.scale };
      panStartRef.current = null;
    }
  };

  const handlePointerDown = (e: PointerEvent<HTMLDivElement>) => {
    if (disabled) return;
    pointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });

    if (pointersRef.current.size === 2) {
      startPinchFromActive();
      return;
    }

    if (pointersRef.current.size === 1 && transformRef.current.scale > ZOOM_EPSILON) {
      panStartRef.current = {
        pointerId: e.pointerId,
        x: e.clientX,
        y: e.clientY,
        tx: transformRef.current.x,
        ty: transformRef.current.y,
      };
    }
  };

  const handlePointerMove = (e: PointerEvent<HTMLDivElement>) => {
    if (disabled || !pointersRef.current.has(e.pointerId)) return;
    pointersRef.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
    const rect = containerRef.current?.getBoundingClientRect() ?? null;

    if (pointersRef.current.size >= 2 && pinchStartRef.current) {
      const pts = Array.from(pointersRef.current.values());
      if (pts[0] && pts[1]) {
        const dist = pointerDistance(pts[0], pts[1]);
        const nextScale = pinchStartRef.current.scale * (dist / pinchStartRef.current.dist);
        setTransform((prev) => clampTransform({ ...prev, scale: nextScale }, rect));
      }
      return;
    }

    const pan = panStartRef.current;
    if (pan && pan.pointerId === e.pointerId && transformRef.current.scale > ZOOM_EPSILON) {
      const dx = e.clientX - pan.x;
      const dy = e.clientY - pan.y;
      setTransform((prev) =>
        clampTransform({ scale: prev.scale, x: pan.tx + dx, y: pan.ty + dy }, rect),
      );
    }
  };

  const handlePointerRelease = (e: PointerEvent<HTMLDivElement>) => {
    pointersRef.current.delete(e.pointerId);
    if (pointersRef.current.size < 2) {
      pinchStartRef.current = null;
    }
    if (panStartRef.current?.pointerId === e.pointerId) {
      panStartRef.current = null;
    }
    if (pointersRef.current.size === 1 && transformRef.current.scale > ZOOM_EPSILON) {
      const entry = Array.from(pointersRef.current.entries())[0];
      if (entry) {
        const [id, pt] = entry;
        panStartRef.current = {
          pointerId: id,
          x: pt.x,
          y: pt.y,
          tx: transformRef.current.x,
          ty: transformRef.current.y,
        };
      }
    }
  };

  const handleDoubleClick = (e: React.MouseEvent<HTMLDivElement>) => {
    if (isZoomed) {
      e.stopPropagation();
      resetZoom();
      return;
    }
    onUnzoomedDoubleClick?.();
  };

  return (
    <Box
      ref={containerRef}
      data-testid="pinch-zoom-surface"
      data-zoom={transform.scale.toFixed(2)}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={handlePointerRelease}
      onPointerCancel={handlePointerRelease}
      onDoubleClick={handleDoubleClick}
      sx={{
        position: 'absolute',
        inset: 0,
        overflow: 'hidden',
        touchAction: isZoomed ? 'none' : 'pan-y pinch-zoom',
        userSelect: 'none',
      }}
    >
      <Box
        sx={{
          position: 'absolute',
          inset: 0,
          transform: `translate3d(${transform.x}px, ${transform.y}px, 0) scale(${transform.scale})`,
          transformOrigin: 'center center',
          willChange: isZoomed ? 'transform' : undefined,
        }}
      >
        {children}
      </Box>

      {isZoomed && (
        <Chip
          size="small"
          clickable
          data-testid="pinch-zoom-reset-chip"
          icon={<ZoomOutMapIcon sx={{ fontSize: 14, color: '#5eead4 !important' }} />}
          label={`${transform.scale.toFixed(1)}×`}
          aria-label={t('live.resetZoom')}
          onPointerDown={(e) => e.stopPropagation()}
          onDoubleClick={(e) => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation();
            resetZoom();
          }}
          sx={{
            position: 'absolute',
            top: 38,
            left: 10,
            zIndex: 4,
            height: 26,
            fontWeight: 700,
            fontSize: '0.72rem',
            bgcolor: 'rgba(10, 14, 20, 0.86)',
            color: '#f1f5f9',
            border: '1px solid rgba(148, 163, 184, 0.32)',
            '&:hover': { bgcolor: 'rgba(30, 41, 59, 0.9)' },
          }}
        />
      )}
    </Box>
  );
}
