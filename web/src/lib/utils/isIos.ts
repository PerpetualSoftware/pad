/** iPhone, iPad or iPod. An iPad asking for desktop sites calls itself a Mac, but has touch. */
export function isIos(ua: string, maxTouchPoints: number): boolean {
	return /iPhone|iPad|iPod/.test(ua) || (ua.includes('Macintosh') && maxTouchPoints > 1);
}
