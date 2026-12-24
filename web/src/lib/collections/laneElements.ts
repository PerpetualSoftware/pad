// Which lane a rendered `.column-cards` stands for. Kept beside the DOM, not in
// it: a relation lane's key holds a stored id, which the board never renders.
const keys = new WeakMap<Element, string>();

/** An attachment that names the lane's element. */
export const laneElement = (key: string) => (el: Element) => {
	keys.set(el, key);
};

export const laneOf = (el: Element): string | undefined => keys.get(el);
