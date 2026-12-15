(() => {
  const home = document.querySelector('.oc-home');
  if (!home) return;
  const hero = home.querySelector('.oc-hero');
  const tour = home.querySelector('#product-tour');
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  for (const link of hero.querySelectorAll('a[href="#product-tour"]')) {
    link.addEventListener('click', event => {
      if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || reduced.matches) return;
      event.preventDefault();
      if (location.hash !== link.hash) history.pushState(null, '', link.hash);
      tour.focus({ preventScroll: true });
      tour.scrollIntoView({ behavior: 'smooth', block: 'start' });
    });
  }
  const scenes = [...home.querySelectorAll('.oc-scene')];
  let frame = null;
  const clamp = value => Math.max(0, Math.min(1, value));

  const render = () => {
    frame = null;
    // Read layout before writing transforms; one update per animation frame.
    const rect = hero.getBoundingClientRect();
    const progress = clamp(-rect.top / (rect.height * 0.45));
    const compact = innerWidth <= 640;
    const positions = scenes.filter(scene => !scene.inert).map(scene => ({
      visual: scene.querySelector('.oc-scene-visual'),
      progress: clamp((innerHeight - scene.getBoundingClientRect().top) / innerHeight),
    }));
    hero.style.setProperty('--oc-hero-tilt', `${(compact ? 3 : 9) * (1 - progress)}deg`);
    hero.style.setProperty('--oc-hero-scale', `${1 + progress * (compact ? 0.03 : 0.05)}`);
    hero.style.setProperty('--oc-thread-drift', `${progress * (compact ? 90 : 230)}px`);
    for (const position of positions) {
      position.visual.style.setProperty('--oc-scene-shift', `${(1 - position.progress) * (compact ? 25 : 65)}px`);
    }
  };

  const schedule = () => {
    if (frame === null) frame = requestAnimationFrame(render);
  };

  addEventListener('scroll', schedule, { passive: true });
  addEventListener('resize', schedule, { passive: true });
  home.addEventListener('oc-tour-change', schedule);
  home.dataset.motion = 'on';
  schedule();
})();
