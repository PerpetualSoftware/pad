import { mount } from 'svelte';
import PlanProgress from './PlanProgress.svelte';
import { connectApp } from './bridge';

mount(PlanProgress, { target: document.getElementById('app')!, props: { connect: handlers => connectApp(handlers, 'Pad plan progress') } });
