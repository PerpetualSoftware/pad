const DEFAULT_IOS_BODY_PX = 17;
const MIN_VALID_PX = 14;
const MAX_VALID_PX = 60;
const SYSTEM_TEXT_FACTOR_PROP = '--system-text-factor';

let active = false;

/**
 * Measure iOS Dynamic Type via the `-apple-system-body` font keyword and expose
 * its ratio against the 17px default as `--system-text-factor` on `:root`.
 * Safe during SSR and on non-WebKit browsers; returns a cleanup function.
 */
export function startDynamicType(): () => void {
	if (active) return () => {};
	if (typeof window === 'undefined' || typeof document === 'undefined') return () => {};
	if (typeof CSS === 'undefined' || typeof CSS.supports !== 'function') return () => {};
	if (!CSS.supports('font', '-apple-system-body')) return () => {};

	const host = document.body ?? document.documentElement;
	if (!host) return () => {};

	active = true;

	const probe = document.createElement('span');
	probe.setAttribute('aria-hidden', 'true');
	probe.textContent = 'M';
	probe.style.position = 'absolute';
	probe.style.top = '0';
	probe.style.left = '0';
	probe.style.margin = '0';
	probe.style.padding = '0';
	probe.style.border = '0';
	probe.style.whiteSpace = 'nowrap';
	probe.style.visibility = 'hidden';
	probe.style.pointerEvents = 'none';
	probe.style.userSelect = 'none';
	probe.style.setProperty('font', '-apple-system-body');
	host.appendChild(probe);

	const measure = () => {
		const size = Number.parseFloat(window.getComputedStyle(probe).fontSize);
		if (Number.isFinite(size) && size >= MIN_VALID_PX && size <= MAX_VALID_PX) {
			document.documentElement.style.setProperty(
				SYSTEM_TEXT_FACTOR_PROP,
				String(size / DEFAULT_IOS_BODY_PX),
			);
		} else {
			document.documentElement.style.removeProperty(SYSTEM_TEXT_FACTOR_PROP);
		}
	};

	measure();

	let observer: ResizeObserver | null = null;
	if (typeof ResizeObserver === 'function') {
		observer = new ResizeObserver(() => {
			measure();
		});
		observer.observe(probe);
	}

	const onVisibilityChange = () => {
		if (document.visibilityState === 'visible') {
			measure();
		}
	};
	const onPageShow = () => {
		measure();
	};

	document.addEventListener('visibilitychange', onVisibilityChange);
	window.addEventListener('pageshow', onPageShow);

	let stopped = false;
	return () => {
		if (stopped) return;
		stopped = true;
		active = false;
		observer?.disconnect();
		document.removeEventListener('visibilitychange', onVisibilityChange);
		window.removeEventListener('pageshow', onPageShow);
		probe.remove();
	};
}
