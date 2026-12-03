<!-- Like StubComponent, but it also puts a marker in the DOM, so a suite can
     assert that a child is MOUNTED or NOT (a recorded prop object cannot say
     which: it is never removed). The marker names the child by a prop only
     that child receives. -->
<script lang="ts">
	const props: Record<string, unknown> = $props();
	const sink = (globalThis as { __stubProps?: Record<string, unknown>[] }).__stubProps;
	if (sink) sink.push(props);
	const kind = typeof props.onComment === 'function' ? 'bubble-menu' : 'link-popover';
</script>

<div data-probe={kind}></div>
