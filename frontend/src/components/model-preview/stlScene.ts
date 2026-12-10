import {
  AmbientLight, BufferAttribute, BufferGeometry, DirectionalLight, DoubleSide,
  Mesh, MeshStandardMaterial, PerspectiveCamera, Scene, WebGLRenderer,
} from 'three';
import { OrbitControls } from 'three/addons/controls/OrbitControls.js';

export function mountStlScene(host: HTMLDivElement, positions: Float32Array, onContextLost: () => void) {
  const renderer = new WebGLRenderer({ antialias: true, alpha: true });
  const canvas = renderer.domElement;
  const scene = new Scene();
  const camera = new PerspectiveCamera(38, 1, 0.01, 50);
  camera.up.set(0, 0, 1);
  const mesh = new Mesh(new BufferGeometry(), new MeshStandardMaterial({ side: DoubleSide }));
  const key = new DirectionalLight(0xffffff, 2);
  key.position.set(3, -4, 5);
  scene.add(mesh, new AmbientLight(0xffffff, 1.3), key);
  const controls = new OrbitControls(camera, canvas);
  controls.minDistance = 0.3;
  controls.maxDistance = 20;

  const onKey = (event: KeyboardEvent) => {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const step = Math.PI / 12;
    switch (event.key) {
      case 'ArrowLeft': controls.rotateLeft(step); break;
      case 'ArrowRight': controls.rotateLeft(-step); break;
      case 'ArrowUp': controls.rotateUp(step); break;
      case 'ArrowDown': controls.rotateUp(-step); break;
      case '+': case '=': controls.dollyIn(0.85); break;
      case '-': controls.dollyOut(0.85); break;
      default: return;
    }
    event.preventDefault();
  };

  const draw = () => renderer.render(scene, camera);
  const reset = () => {
    const distance = 3.2 / Math.min(1, camera.aspect);
    camera.position.set(1, -1.35, 0.9).setLength(distance);
    controls.target.set(0, 0, 0);
    controls.update();
    draw();
  };
  let sized = false;
  const resize = new ResizeObserver(() => {
    const { clientWidth: width, clientHeight: height } = host;
    if (!width || !height) return;
    camera.aspect = width / height;
    camera.updateProjectionMatrix();
    renderer.setSize(width, height, false);
    if (!sized) { sized = true; reset(); } else draw();
  });
  const dispose = () => {
    resize.disconnect();
    controls.removeEventListener('change', draw);
    controls.dispose();
    canvas.removeEventListener('keydown', onKey);
    canvas.removeEventListener('webglcontextlost', onContextLost);
    mesh.geometry.dispose();
    mesh.material.dispose();
    renderer.dispose();
    renderer.forceContextLoss();
    canvas.remove();
  };
  try {
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
    mesh.geometry.setAttribute('position', new BufferAttribute(positions, 3));
    mesh.geometry.computeVertexNormals();
    canvas.setAttribute('aria-label', 'STL model');
    canvas.setAttribute('aria-description', 'Use the arrow keys to rotate, plus and minus to zoom.');
    canvas.tabIndex = 0;
    canvas.addEventListener('keydown', onKey);
    host.append(canvas);
    controls.addEventListener('change', draw);
    canvas.addEventListener('webglcontextlost', onContextLost);
    resize.observe(host);
  } catch (error) {
    dispose();
    throw error;
  }
  return { reset, dispose };
}
