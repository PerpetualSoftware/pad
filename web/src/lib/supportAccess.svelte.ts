import { authStore } from '#lib/stores/auth.svelte.ts';

export function supportName() {
	return authStore.cloudMode ? 'Pad support' : "This server's administrators";
}

export function supportTime(iso: string, now: number, hourly = false) {
	const date = new Date(iso);
	const day = date.toDateString() === new Date(now).toDateString()
		? '' : date.toLocaleDateString('en-US', { dateStyle: 'medium' }) + ' ';
	const time = date.toLocaleTimeString('en-US', { hour: 'numeric', minute: hourly ? undefined : '2-digit' });
	return day + (hourly ? 'around ' : '') + time;
}

export function timeLeft(iso: string, now: number) {
	const minutes = Math.floor((Date.parse(iso) - now) / 60000);
	if (minutes < 1) return 'less than a minute';
	const days = Math.floor(minutes / 1440);
	const hours = Math.floor(minutes / 60) % 24;
	const parts = [];
	if (days) parts.push(days + (days === 1 ? ' day' : ' days'));
	if (hours) parts.push(hours + (hours === 1 ? ' hour' : ' hours'));
	const rest = minutes % 60;
	if (rest && parts.length < 2) parts.push(rest + (rest === 1 ? ' minute' : ' minutes'));
	return parts.join(' ');
}

// Wake at the next expiration even if it falls between minute ticks.
export function supportClock(expirations: () => string[]) {
	let now = $state(Date.now());
	$effect(() => {
		const ends = expirations().map(Date.parse);
		let timer: ReturnType<typeof setTimeout>;
		function update() {
			const current = Date.now();
			now = current;
			const next = Math.min(...ends.filter(end => end > current));
			if (Number.isFinite(next)) timer = setTimeout(update, Math.min(60000, next - current));
		}
		update();
		return () => clearTimeout(timer);
	});
	return { get now() { return now; } };
}
