// The 3D world, drawn by Three.js: land, sea, sky, light and everything that
// stands. What stands where is world-town.js; what a building looks like is
// world-models.js. It draws only when it is told to.
//
// Ten thousand buildings are drawn as copies of a few models: one call to the
// graphics card for each model, near or far. Which copies are in view, and
// which are near, is worked out here for every picture.

import { project, unproject } from "./map-geo.js";
import { peopleOf, TALL } from "./map-queue.js";
import { lifeOf, shipAt, gullAt, personAt, FOLK } from "./world-life.js";
import { buildTown, doorsOf } from "./world-town.js";
import { modelOf, blockOf } from "./world-models.js";
import { linear, JOINT, PAT, tone } from "./world-mesh.js";
import { hitBox, PLOT, SEA } from "./world-geo.js";
import { thin } from "./world-arcs.js";
import { thick } from "./world-bundles.js";
import { outOf } from "./world-layout.js";
import { glowOf, columnOf, columnHeight } from "./world-glow.js";
import { paintTheotokos, APSE } from "./world-icon.js";

const MOST_RACES = 60, LINERS = ["citizen0", "citizen1", "citizen2", "citizen3", "citizen4", "outcast"], IN_LINE = 160;
const SUN = [-0.84, 0.25, 0.46], MOON = [-0.62, 0.62, 0.48], HAZE = 0xf0c48e, GOLD = 0xffc93c, INK = 0x2a0b2e;
const PLAIN = 0.2;                      // how far scenery is toned down against a resource
const NEAR = 260;                       // metres within which a building has its windows
const PROPS = { bollard: 300, stele: 700, stoa: 3000, stall: 520, crane: 1500, fountain: 1200, standard: 2600, standards: 1500, tree: 3000, olive: 2400, pine: 3400, plinth: 2600, lamp: 420, cart: 480, goods: 420, farm: 5200, beacon: 5000 };
const MASS = 620;                       // metres past which a plain house is two boxes
const BLOCK_AT = 1200;                  // and a resource's building a body and a roof
const HIGH = 1500;                      // metres from which everything is drawn at once
const SPECK = 2100;                     // and there, a plain house is one box
const PUFFS = 4, MOST_SMOKES = 60;
const LOW = 0.1;                        // how high is left of what is not asked for

// Said twice, once for each step of the shader.
const NOISE = `
float hash21(vec2 p) { p = fract(p * vec2(123.34, 456.21)); p += dot(p, p + 45.32); return fract(p.x * p.y); }
float soft(vec2 p) { vec2 i = floor(p), f = fract(p); f = f * f * (3. - 2. * f); return mix(mix(hash21(i), hash21(i + vec2(1, 0)), f.x), mix(hash21(i + vec2(0, 1)), hash21(i + vec2(1, 1)), f.x), f.y); }
`;

// The cities, where lamps are lit at night: how much of their light there is
// somewhere, 1 inside and nothing a little way out.
const CITIES = 8;
const TOWNS = `
uniform vec4 uTowns[${CITIES}];
float lampsAt(vec2 p, float soft_) { float g = 0.; for (int i = 0; i < ${CITIES}; i++) if (uTowns[i].z > 0.) g = max(g, 1. - smoothstep(uTowns[i].z, uTowns[i].z + soft_, distance(p, uTowns[i].xy))); return g; }
`;

// The sky by the direction one looks in. The haze over the land and the sea is
// the sky at the horizon, so that far away they become one.
const SKY = `
uniform float uNight;
vec3 skyAt(vec3 v, vec3 sun) {
  float h = max(v.y, 0.), s = max(dot(v, sun), 0.);
  if (uNight > .5) {
    vec3 n = mix(vec3(.046, .074, .145), vec3(.022, .042, .105), smoothstep(0., .22, h));
    return mix(n, vec3(.007, .015, .050), smoothstep(.15, .8, h)) + vec3(.55, .68, 1.) * (pow(s, 5.) * .055 + pow(s, 90.) * .16);
  }
  vec3 c = mix(vec3(.93, .63, .33), vec3(.80, .60, .47), smoothstep(0., .14, h));
  c = mix(c, vec3(.25, .39, .63), smoothstep(.08, .60, h));
  c = mix(c, vec3(.62, .56, .56), .45 * (1. - smoothstep(-.6, .5, dot(v, sun))) * (1. - smoothstep(.0, .3, h)));
  return c + vec3(1., .55, .18) * (pow(s, 6.) * .26 + pow(s, 60.) * .5);
}`;

const WALKING = 10;
export async function createWorldScene(host) {
  // Imported here rather than at the top: no other view needs it.
  const T = await import("./vendor/three.min.js");
  const small = window.innerWidth < 900;
  const canvas = document.createElement("canvas");
  canvas.setAttribute("aria-hidden", "true");
  const renderer = new T.WebGLRenderer({ canvas, antialias: true, powerPreference: "high-performance" });
  renderer.toneMapping = T.ACESFilmicToneMapping; renderer.toneMappingExposure = 1.06;
  renderer.shadowMap.enabled = true;
  renderer.info.autoReset = false;
  host.prepend(canvas);
  let lost = false;
  canvas.addEventListener("webglcontextlost", (ev) => { ev.preventDefault(); lost = true; });
  canvas.addEventListener("webglcontextrestored", () => { lost = false; if (api.onRestored) api.onRestored(); });

  const scene = new T.Scene(), camera = new T.PerspectiveCamera(50, 1, 1, 30000);
  scene.fog = new T.Fog(HAZE, 500, 9000);
  const air = new T.HemisphereLight(0xb9c6ee, 0xb98350, 1.5);
  scene.add(air);
  const sun = new T.SunLight(0xffc27c, 4.7);
  sun.position.set(...SUN).multiplyScalar(1000);
  sun.castShadow = true; sun.shadow.mapSize.set(small ? 1024 : 2048, small ? 1024 : 2048);
  scene.add(sun);
  const clock = { value: 0 }, sunAt = { value: new T.Vector3(...SUN).normalize() };
  const dark = { value: 0 }, towns = { value: Array.from({ length: CITIES }, () => new T.Vector4()) };

  // ---- materials ----
  // One material for all that is built. `look` belongs to each copy: how far
  // it is faded, how lit its windows are, how solid it is and how sooty.
  const stone = new T.MeshLambertMaterial({ vertexColors: true });
  // A copy that walks says how far its legs are apart in the place where a
  // building has its light, with WALKING added. The graphics card swings them,
  // so that a crowd costs what it did when it stood still.
  const WALKS = `if (pat > 19.5) {
  float joint = pat < 21.5 ? ${JOINT.leg} : pat < 23.5 ? ${JOINT.arm} : ${JOINT.hoof};
  if (look.y > 5.) { float a = (look.y - ${WALKING}.) * (mod(pat, 2.) < .5 ? 1. : -1.), u = joint - position.y; transformed.x += u * sin(a); transformed.y += u * (1. - cos(a)); }
  vPat = 0.;
}
if (look.y > 5.) vLook.y = 1.;`;
  stone.onBeforeCompile = (s) => {
    s.uniforms.uSun = sunAt; s.uniforms.uTime = clock; s.uniforms.uNight = dark; s.uniforms.uTowns = towns;
    s.vertexShader = s.vertexShader.replace("#include <common>", `#include <common>
attribute float pat; attribute float lie; attribute vec4 look; varying float vPat; varying vec4 vLook; varying vec3 vP; varying vec3 vQ; varying vec3 vN; varying vec3 vW; varying float vTint;`)
      .replace("#include <begin_vertex>", `#include <begin_vertex>
vPat = pat; vLook = look;
${WALKS}
vP = vQ = position; vN = normal; vec4 wp = vec4(position, 1.);
vTint = .5;
#ifdef USE_INSTANCING
vTint = fract(sin(dot(floor(instanceMatrix[3].xz), vec2(12.9898, 78.233))) * 43758.547);
wp = instanceMatrix * wp;
// A brick is as large as a brick, however large the building is made.
vP *= vec3(length(instanceMatrix[0].xyz), length(instanceMatrix[1].xyz), length(instanceMatrix[2].xyz));
#endif
// The stones of a pavement lie the way its street does.
if (lie != 0.) { float lc = cos(lie), ls = sin(lie); vP.xz = vec2(vP.x * lc + vP.z * ls, vP.z * lc - vP.x * ls); }
vW = wp.xyz;`);
    s.fragmentShader = s.fragmentShader.replace("#include <common>", `#include <common>
uniform vec3 uSun; uniform float uTime; varying float vPat; varying vec4 vLook; varying vec3 vP; varying vec3 vQ; varying vec3 vN; varying vec3 vW; varying float vTint;${NOISE}${SKY}${TOWNS}`)
      .replace("#include <color_fragment>", `#include <color_fragment>
{
  // A pale thing lets some of what is behind it through, as a fine sieve.
  float solid = vLook.z;
  if (solid < .99 && fract(52.9829189 * fract(dot(floor(gl_FragCoord.xy), vec2(.06711056, .00583715)))) > solid) discard;
  float px = length(fwidth(vP)), fine = 1. - smoothstep(.12, .7, px), rough = 1. - smoothstep(.5, 2.4, px);
  float along = abs(vN.x) > abs(vN.z) ? vP.z : vP.x;
  vec3 c = diffuseColor.rgb;
  if (vPat > .5 && vPat < 1.5) {
    // Four courses of brick, then two of white stone.
    float y = fract(vP.y / 1.7), band = smoothstep(.66, .69, y) - smoothstep(.97, 1., y);
    c = mix(c, vec3(.80, .70, .52), band * .75 * rough);
    float row = floor(vP.y / .212), j = min(abs(fract(vP.y / .212) - .5), 1.) ;
    c *= 1. - fine * (smoothstep(.36, .5, j) * .32 + (step(.93, fract(along / .62 + .5 * mod(row, 2.))) * .22)) * (1. - band);
    if (rough > 0.) {
    c *= .86 + .28 * soft(vec2(along, vP.y) * .5);
    c *= 1. + fine * .30 * (hash21(vec2(floor(along / .62 + .5 * mod(row, 2.)), row)) - .5) * (1. - band);
    // Rain runs down from the ledges and damp comes up from the street.
    c *= 1. - .20 * soft(vec2(along * 1.4, vP.y * .09)) - .22 * (1. - smoothstep(.0, 3.2, vP.y + 2. * soft(vec2(along * .6, 1.))));
    } else c *= .87;
  } else if (vPat > 1.5 && vPat < 2.5) {
    float a = abs(vN.x) > abs(vN.z) ? vP.z : vP.x;
    // No two roofs are of one age: some are new and red, some old and grey,
    // and each has patches of other tiles and a little moss.
    float old = rough > 0. ? soft(vW.xz * .23) * .6 + soft(vP.xz * 1.3 + vTint * 40.) * .4 : soft(vW.xz * .23);
    c *= mix(vec3(.74, .70, .68), vec3(1.20, 1.10, .98), vTint) * (.78 + .42 * old);
    if (rough > 0.) c = mix(c, vec3(.20, .19, .09), smoothstep(.62, .86, soft(vW.xz * .7 + 9.)) * .35 * step(.35, vTint));
    c *= 1. - rough * .30 * smoothstep(.2, .5, abs(fract(a / .8) - .5)) - fine * .16 * step(.82, fract(vP.y / .42));
    c *= 1. + fine * .22 * (hash21(floor(vec2(a / .8, vP.y / .42))) - .5);
  } else if (vPat > 2.5 && vPat < 3.5) {
    vec2 q = abs(vN.y) > .5 ? vP.xz / vec2(1.9, 1.2) : vec2(along / 1.6, vP.y / .8);
    q.x += .5 * mod(floor(q.y), 2.);
    vec2 e = abs(fract(q) - .5);
    c *= 1. - rough * .26 * max(smoothstep(.44, .49, e.x), smoothstep(.41, .48, e.y));
    c *= .9 + .2 * mix(.5, hash21(floor(q)), rough);
  } else if (vPat > 7.5 && abs(vN.y) < .5) {
    // The front of a plain house: shops below, arched windows above. They
    // are painted here, so a whole city of them is a few boxes.
    float a = abs(vN.x) > abs(vN.z) ? vQ.z : vQ.x, shop = 1. - step(4.2, vQ.y);
    vec2 size = mix(vec2(3., 3.3), vec2(4., 4.2), shop), q = vec2(a, vQ.y - 4.2 * (1. - shop)) / size, id = floor(q);
    vec2 m = (fract(q) - vec2(.5, 0.)) * size; float R = mix(.52, 1.15, shop), foot = mix(.85, -1., shop), top = mix(1.95, 2.35, shop), h = hash21(id + floor(vW.xz / 40.) * 3.1);
    float s = m.y > top ? length(vec2(m.x, m.y - top)) - R : max(abs(m.x) - R, foot - m.y), e = max(px, .02);
    c *= mix(vec3(.86, .80, .76), vec3(1.10, 1.06, 1.0), vTint) * .9;
    if (rough > 0.) {
    c *= 1.09 - .22 + .22 * soft(vec2(a, vP.y) * .45) - .20 * soft(vec2(a * 2.2, vP.y * .18));
    // Plaster has fallen off here and there, and the brick shows.
    float bare = smoothstep(.70, .76, soft(vec2(a * .34 + vTint * 60., vQ.y * .30))) * rough;
    c = mix(c, vec3(.42, .17, .10) * (.8 + .4 * hash21(floor(vec2(a / .5, vQ.y / .22)))), bare * .8);
    c = mix(c, c * 1.16, (1. - smoothstep(.16, .16 + e, s)) * rough * .8);
    }
    vec3 hole = h < .62 ? vec3(.030, .020, .018) + .02 * h : h < .8 ? vec3(.10, .055, .03) : vec3(.05, .075, .055);
    c = mix(mix(c, hole, .30), mix(c, hole, 1. - smoothstep(-e, e, s)), 1. - smoothstep(.35, 1.6, px));
    // Little light comes down into a street.
    c *= .62 + .38 * smoothstep(-2., 15., vQ.y);
  } else if (vPat > 6.5) c *= .92 + .16 * soft(vec2(along, vP.y) * .8);
  else if (vPat < .5 && abs(vN.y) > .9) c *= .92 + .16 * soft(vW.xz * .35);
  // By moonlight a wall is pale on the side of the moon and nearly dark behind.
  if (uNight > .5 && abs(vN.y) < .5) c *= mix(vPat > 7.5 ? .50 : .68, 1.16, smoothstep(-.35, .75, dot(normalize(cross(dFdx(vW), dFdy(vW))), normalize(vec3(uSun.x, 0., uSun.z)))));
  c = mix(c, vec3(.055, .045, .05), vLook.w);
  c = mix(c, vec3(.60, .45, .26), vLook.x * .72);
  diffuseColor.rgb = c;
}`)
      .replace("#include <emissivemap_fragment>", `#include <emissivemap_fragment>
{
  vec3 V = normalize(cameraPosition - vW), Nw = normalize(cross(dFdx(vW), dFdy(vW)));
  float keep = (1. - vLook.x) * (1. - vLook.w);
  if (vPat > 3.5 && vPat < 4.5) {
    // Lamplight behind panes of alabaster.
    vec2 g = abs(fract(vec2(abs(vN.x) > abs(vN.z) ? vP.z : vP.x, vP.y) / .45) - .5);
    float bars = (1. + .9 * uNight) - .4 * (1. - smoothstep(.12, .6, length(fwidth(vP)))) * step(.42, max(g.x, g.y));
    // Not every room has as many lamps, and a flame is never quite still.
    vec2 room = floor(vec2((abs(vN.x) > abs(vN.z) ? vP.z : vP.x) / 3., vP.y / 3.6)); float lamp = hash21(room + floor(vTint * 97.));
    float glow = mix(.42, 1.22, lamp) * (1. + .07 * sin(uTime * (3. + 4. * lamp) + lamp * 40.));
    totalEmissiveRadiance += mix(vec3(.92, .34, .06), vec3(.98, .52, .17), lamp) * vLook.y * keep * bars * glow;
    diffuseColor.rgb = mix(vec3(.035, .03, .05), diffuseColor.rgb * .55, vLook.y);
  } else if (vPat > 5.5 && vPat < 6.5) {
    float s = pow(max(dot(normalize(uSun + V), Nw), 0.), 24.);
    totalEmissiveRadiance += (diffuseColor.rgb * .28 + vec3(1.3, .85, .3) * s) * keep;
  } else if (vPat > 4.5 && vPat < 5.5) {
    float w = soft(vW.xz * .35 + uTime * .25) + soft(vW.zx * .6 - uTime * .2);
    totalEmissiveRadiance += mix(vec3(.015, .06, .07), vec3(.42, .36, .26), smoothstep(1.25, 1.75, w) * (1. - smoothstep(.3, 2.5, length(fwidth(vW.xz))))) * keep * (1. - .75 * uNight);
  }
  if (uNight > .5 && keep > 0.) {
    float px = length(fwidth(vP));
    // What works has lamps at its door, and its front is lit by them from below.
    if (vPat < 7.5 && vLook.y > .5 && vN.z > .5) totalEmissiveRadiance += vec3(1., .50, .17) * diffuseColor.rgb * keep * vLook.y * .85 * exp(-max(vQ.y, 0.) * .20);
    if (vPat > 7.5 && abs(vN.y) < .5) {
      // In some rooms of the plain houses somebody is awake: an oil lamp, far
      // less than what burns in a resource. From afar the rooms run together.
      float a = abs(vN.x) > abs(vN.z) ? vQ.z : vQ.x, shop = 1. - step(4.2, vQ.y);
      vec2 size = mix(vec2(3., 3.3), vec2(4., 4.2), shop), q = vec2(a, vQ.y - 4.2 * (1. - shop)) / size, id = floor(q), m = (fract(q) - vec2(.5, 0.)) * size;
      float R = mix(.52, 1.15, shop), foot = mix(.85, -1., shop), top = mix(1.95, 2.35, shop), h = hash21(id + floor(vTint * 97.) * 5.3 + 1.7);
      float s = m.y > top ? length(vec2(m.x, m.y - top)) - R : max(abs(m.x) - R, foot - m.y), e = max(px, .02), awake = step(h, mix(.34, .5, shop));
      vec3 flame = mix(vec3(.95, .40, .10), vec3(1., .62, .26), hash21(id + 9.));
      totalEmissiveRadiance += flame * keep * mix(awake * (1. - smoothstep(-e, e, s)) * (.55 + .5 * hash21(id + 4.)), .15, smoothstep(.5, 2.2, px));
    } else if (abs(vN.y) > .9 && vW.y < 1.4 && (vPat < .5 || (vPat > 2.5 && vPat < 3.5))) {
      // Lamps at the corners light the streets in pools.
      vec2 c = vW.xz / 34., f = fract(c) - .5; float d = length(f + (vec2(hash21(floor(c)), hash21(floor(c) + 5.)) - .5) * .5);
      totalEmissiveRadiance += vec3(1., .47, .14) * diffuseColor.rgb * keep * lampsAt(vW.xz, 60.) * (.17 + .62 * exp(-d * d * 16.));
    }
  }
}`)
      .replace("#include <fog_fragment>", HAZY);
  };

  const HAZY = `#ifdef USE_FOG
  float hazy = smoothstep(fogNear, fogFar, vFogDepth); hazy = min(1., hazy * hazy * .55 + hazy * .45);
  if (hazy > .004) {
    vec3 way = normalize(vW - cameraPosition); way.y = max(way.y, 0.) * .5;
    hazy *= 1. - .25 * uNight;
    gl_FragColor.rgb = mix(gl_FragColor.rgb, linearToOutputTexel(vec4(toneMapping(skyAt(normalize(way), uSun)), 1.)).rgb, hazy);
  }
#endif`;
  // Smoke is thin at its edges.
  const mist = new T.MeshLambertMaterial({ transparent: true, depthWrite: false });
  mist.onBeforeCompile = (s) => {
    s.vertexShader = s.vertexShader.replace("#include <common>", "#include <common>\nattribute vec4 look; varying vec4 vLook; varying float vEdge;")
      .replace("#include <begin_vertex>", "#include <begin_vertex>\nvLook = look; vEdge = abs(dot(normalize((modelViewMatrix * instanceMatrix * vec4(position, 1.)).xyz), normalize(mat3(modelViewMatrix) * mat3(instanceMatrix) * normal)));");
    s.fragmentShader = s.fragmentShader.replace("#include <common>", "#include <common>\nvarying vec4 vLook; varying float vEdge;")
      .replace("#include <color_fragment>", "diffuseColor = vec4(mix(vec3(.78, .74, .70), vec3(.05, .045, .05), vLook.w), vLook.z * smoothstep(.05, .85, vEdge));");
  };

  const land = new T.MeshLambertMaterial({ color: 0xffffff });
  land.onBeforeCompile = (s) => {
    s.uniforms.uSun = sunAt; s.uniforms.uNight = dark;
    s.vertexShader = s.vertexShader.replace("#include <common>", "#include <common>\nattribute float wild; varying float vWild; varying vec3 vW; varying vec3 vN;")
      .replace("#include <begin_vertex>", "#include <begin_vertex>\nvWild = wild; vW = position; vN = normal;");
    s.fragmentShader = s.fragmentShader.replace("#include <common>", `#include <common>\nuniform vec3 uSun; varying float vWild; varying vec3 vW; varying vec3 vN;${NOISE}${SKY}`)
      .replace("#include <color_fragment>", `#include <color_fragment>
{
  vec2 p = vW.xz / ${PLOT}.;
  float px = length(fwidth(vW.xz)), near = 1. - smoothstep(1., 6., px);
  float n = soft(p * .9) * .6 + soft(p * 3.1) * .4;
  vec3 c = mix(vec3(.46, .36, .15), vec3(.30, .29, .11), n);
  // Farms: strips of corn, stubble and green, in the low country.
  vec2 q = p + vec2(soft(p * .13), soft(p.yx * .13)) * 3.;
  vec2 farm = floor(q / 7.), in7 = q - farm * 7.;
  float across = step(.5, hash21(farm)), a = mix(in7.x, in7.y, across), b = mix(in7.y, in7.x, across);
  vec2 strip = vec2(floor(a / 1.15), floor(b / 3.4)) + farm * 9.;
  float h = hash21(strip + 3.7);
  vec3 crop = h < .3 ? vec3(.64, .44, .13) : h < .5 ? vec3(.55, .42, .19) : h < .72 ? vec3(.33, .37, .12) : h < .88 ? vec3(.44, .29, .14) : vec3(.70, .53, .22);
  float row = abs(fract(a * 9.) - .5);
  crop *= 1. - near * .28 * smoothstep(.25, .5, row);
  float edge = min(min(fract(a / 1.15), 1. - fract(a / 1.15)) * 1.15, min(fract(b / 3.4), 1. - fract(b / 3.4)) * 3.4);
  crop = mix(vec3(.23, .27, .10), crop, smoothstep(.03, .07 + px * .02, edge));
  float field = smoothstep(.34, .4, hash21(farm + 11.)) * smoothstep(.5, .95, vWild) * (1. - smoothstep(9., 22., vW.y)) * smoothstep(-.2, .5, vW.y) * smoothstep(.93, .98, vN.y);
  c = mix(c, crop, field);
  // Scrub on the hills, bare rock where it is steep, sand by the water.
  float up = smoothstep(14., 60., vW.y);
  c = mix(c, mix(vec3(.22, .25, .10), vec3(.42, .34, .20), soft(p * .55)), up * .85);
  c = mix(c, vec3(.46, .38, .29), smoothstep(.1, .34, 1. - vN.y) * smoothstep(4., 30., vW.y));
  c = mix(vec3(.72, .56, .33), c, smoothstep(-.5, .25, vW.y));
  diffuseColor.rgb = c;
}`)
      .replace("#include <fog_fragment>", HAZY);
  };

  const sky = new T.Mesh(new T.SphereGeometry(1, 32, 20), new T.ShaderMaterial({
    side: T.BackSide, depthWrite: false, depthTest: false, fog: false, uniforms: { uSun: sunAt, uTime: clock, uNight: dark },
    vertexShader: "varying vec3 d; void main() { d = position; vec4 p = projectionMatrix * mat4(mat3(viewMatrix)) * vec4(position, 1.); gl_Position = vec4(p.xy, p.w * .99999, p.w); }",
    fragmentShader: `varying vec3 d; uniform vec3 uSun; uniform float uTime;${NOISE}${SKY}
void main() {
  vec3 v = normalize(d); float h = max(v.y, 0.), s = max(dot(v, uSun), 0.);
  vec3 c = skyAt(v, uSun) + (uNight > .5 ? vec3(1.7, 1.75, 1.8) * smoothstep(.99955, .9997, s) * (.78 + .22 * soft(v.xy * 90.)) : vec3(3., 2.2, 1.1) * smoothstep(.9994, .9997, s));
  if (uNight > .5) {
    // Stars: one in some of the cells of a grid round the viewer, few of them bright.
    vec3 a = abs(v); vec2 u = a.y > a.x && a.y > a.z ? v.xz / a.y : a.x > a.z ? v.yz / a.x + 7. : v.xy / a.z + 13.;
    for (int i = 0; i < 2; i++) {
      vec2 g = u * (i == 0 ? 46. : 95.), id = floor(g); float r = hash21(id + float(i) * 31.), big = hash21(id + 3.3);
      vec2 at = vec2(hash21(id + 1.1), hash21(id + 2.2)) * .6 + .2; float d = length(fract(g) - at), w = max(length(fwidth(g)) * .7, .03);
      c += mix(vec3(.75, .85, 1.1), vec3(1.15, .95, .75), hash21(id + 4.4)) * step(r, i == 0 ? .26 : .15) * (1. - smoothstep(w * .4, w * 1.3, d)) * (.18 + .95 * big * big * big) * (.88 + .12 * sin(uTime * (1. + 2. * big) + r * 60.)) * smoothstep(.02, .22, h);
    }
  }
  // Long low clouds, lit from below.
  vec2 q = v.xz / (h + .16);
  float k = soft(q * vec2(1.1, 2.6) + uTime * .004) * .5 + soft(q * vec2(3., 7.) + uTime * .006) * .3 + soft(q * vec2(8., 17.) - uTime * .005) * .2;
  float body = smoothstep(.46, .74, k), rim = smoothstep(.46, .56, k) - smoothstep(.56, .78, k);
  vec3 cloud = mix(vec3(.98, .70, .48), vec3(.56, .45, .52), smoothstep(.02, .5, h) * .8) + vec3(.55, .32, .14) * rim * (.35 + pow(s, 3.));
  if (uNight > .5) cloud = vec3(.040, .055, .105) + vec3(.10, .13, .20) * rim * (.25 + pow(s, 6.));
  c = mix(c, cloud, body * smoothstep(.015, .12, h) * mix(.8, .55, uNight));
  gl_FragColor = vec4(c, 1.);
  #include <tonemapping_fragment>
  #include <colorspace_fragment>
}` }));
  sky.frustumCulled = false; sky.renderOrder = -10;
  scene.add(sky);

  const sea = new T.ShaderMaterial({
    transparent: true, uniforms: { uSun: sunAt, uTime: clock, uNight: dark, uTowns: towns, uHaze: { value: new T.Color(HAZE) }, uFog: { value: new T.Vector3(500, 9000, 0) } },
    vertexShader: "attribute float off; varying float vOff; varying vec3 vW; void main() { vOff = off; vW = position; gl_Position = projectionMatrix * viewMatrix * vec4(position, 1.); }",
    fragmentShader: `uniform vec3 uSun; uniform vec3 uHaze; uniform vec3 uFog; uniform float uTime; varying float vOff; varying vec3 vW;${NOISE}${SKY}${TOWNS}
vec2 swell(vec2 p, float t) { vec2 g = vec2(0.); float a = 1.; mat2 m = mat2(.8, .6, -.6, .8); for (int i = 0; i < 4; i++) { float f = dot(p, vec2(.78, .62)) + t * (1. + .3 * float(i)) + 1.7 * soft(p * .35 + float(i) * 7.); g += a * cos(f) * vec2(.78, .62); p = m * p * 1.93; a *= .62; } return g; }
void main() {
  vec3 V = cameraPosition - vW; float far = length(V); V /= far;
  float px = length(fwidth(vW.xz)), calm = 1. - smoothstep(.8, 9., px);
  vec2 g = swell(vW.xz * .16, uTime * .9) * .075 * calm + (vec2(soft(vW.xz * .035 + uTime * .04), soft(vW.zx * .03 - uTime * .03)) - .5) * .10;
  vec3 N = normalize(vec3(-g.x, 1., -g.y));
  float f = .03 + .97 * pow(1. - max(dot(N, V), 0.), 5.);
  vec3 r = reflect(-V, N); r.y = abs(r.y);
  vec3 up = skyAt(r, uSun) * .92;
  float patch_ = soft(vW.xz * .012 + 3.) * .5 + soft(vW.xz * .045) * .5;
  vec3 deep = mix(vec3(.012, .085, .135), vec3(.02, .15, .19), patch_);
  vec3 body = mix(vec3(.13, .42, .40), deep, smoothstep(.15, 3.2, vOff + (patch_ - .5)));
  if (uNight > .5) body = body * vec3(.07, .10, .16) + vec3(.002, .004, .010);
  vec3 c = mix(body, up, min(f, .82));
  float glint = max(dot(r, uSun), 0.);
  if (uNight > .5) {
    // The moon's road over the water, and the lamps of the shore drawn out in it.
    c += vec3(.62, .74, 1.) * (pow(glint, 90.) * (.30 + .5 * calm) + pow(glint, 9.) * .035);
    float lamps = 1. - smoothstep(0., 3.4, vOff), streak = soft(vec2(dot(vW.xz, normalize(vec2(-V.z, V.x))) * .34, dot(vW.xz, normalize(V.xz)) * .03 + g.x * 4.));
    lamps *= lamps * lampsAt(vW.xz, 160.);
    c += vec3(1., .50, .17) * lamps * mix(smoothstep(.45, .95, streak) * .30, .055, smoothstep(.6, 3., px));
    glint = 0.;
  }
  // Sparks where a small wave turns to the sun.
  vec2 sp = vW.xz * 1.5; float spark = step(.955, hash21(floor(sp) + floor(uTime * 2.5 + hash21(floor(sp)) * 7.))) * (1. - smoothstep(.1, .45, length(fract(sp) - .5)));
  c += vec3(3.2, 2.2, 1.1) * spark * pow(glint, 12.) * (1. - smoothstep(.3, 1.4, px));
  c += vec3(2.8, 1.65, .65) * pow(glint, 160.) * (.4 + calm) + vec3(1.1, .56, .18) * pow(glint, 14.) * (.18 + .25 * calm);
  // Foam runs up the shore and back.
  float wash = vOff * 24. - 1.5 - 2. * sin(uTime * .6 + soft(vW.xz * .05) * 9.), lace = soft(vW.xz * .5 + uTime * .1);
  float foam = (1. - smoothstep(0., 4.5, abs(wash - 3.))) * smoothstep(.35, .7, lace) + (1. - smoothstep(.0, 2., wash)) * .75;
  foam += smoothstep(.80, .86, soft(vW.xz * vec2(.05, .11) + vec2(uTime * .05, 0.))) * smoothstep(.62, .8, lace) * calm * .4 * (1. - smoothstep(.6, 3., px));
  c = mix(c, mix(vec3(.92, .86, .74), vec3(.16, .20, .29), uNight), clamp(foam, 0., 1.) * (1. - smoothstep(3., 14., px)));
  float hazy = smoothstep(uFog.x, uFog.y, far); vec3 way = -V; way.y = 0.;
  c = mix(c, skyAt(normalize(way), uSun), min(1., hazy * hazy * .55 + hazy * .45) * (1. - .25 * uNight));
  gl_FragColor = vec4(c, smoothstep(-.12, .22, vOff) * mix(.72, 1., smoothstep(.1, 1.6, vOff)));
  #include <tonemapping_fragment>
  #include <colorspace_fragment>
}` });

  // ---- shapes, made once ----
  const shapes = new Map();
  function shape(kind, roof, v, fine) {
    const id = [kind, roof, v, fine].join("|");
    if (!shapes.has(id)) {
      const g = v === "block" ? blockOf(kind, roof) : modelOf(kind, roof, v, fine), b = new T.BufferGeometry();
      for (const [name, size] of [["position", 3], ["normal", 3], ["color", 3], ["pat", 1]]) b.setAttribute(name, new T.BufferAttribute(g[name], size));
      shapes.set(id, { geometry: b, reach: Math.hypot(g.reach, g.top), wide: g.reach, top: g.top });
    }
    return shapes.get(id);
  }
  // A copy of a shape many times over. The look of each copy goes with it, so
  // every group has its own geometry that shares the shape's numbers.
  function many(s, n) {
    const g = new T.BufferGeometry();
    for (const [k, a] of Object.entries(s.geometry.attributes)) g.setAttribute(k, a);
    const look = new T.InstancedBufferAttribute(new Float32Array(Math.max(1, n) * 4), 4); look.setUsage(T.DynamicDrawUsage);
    g.setAttribute("look", look);
    const m = new T.InstancedMesh(g, stone, Math.max(1, n));
    m.instanceMatrix.setUsage(T.DynamicDrawUsage);
    m.count = 0; m.frustumCulled = false; m.castShadow = m.receiveShadow = true; m.look = look; m.matrixAutoUpdate = false;
    return m;
  }
  // forget frees what is a copy's own. The numbers of its shape are used by
  // others, and are kept on the graphics card.
  function forget(o) {
    if (o.look) for (const k of ["position", "normal", "color", "pat"]) o.geometry.deleteAttribute(k);
    o.geometry.dispose();
    if (o.isInstancedMesh) o.dispose();
  }
  function place(m, i, x, y, z, c, s, k, look, tall = 1) {
    const a = m.instanceMatrix.array, o = i * 16;
    a[o] = c * k; a[o + 1] = 0; a[o + 2] = -s * k; a[o + 3] = 0; a[o + 4] = 0; a[o + 5] = k * tall; a[o + 6] = 0; a[o + 7] = 0;
    a[o + 8] = s * k; a[o + 9] = 0; a[o + 10] = c * k; a[o + 11] = 0; a[o + 12] = x; a[o + 13] = y; a[o + 14] = z; a[o + 15] = 1;
    m.look.array.set(look, i * 4);
  }
  // Only the copies that are drawn are sent to the graphics card.
  const push = (m) => { for (const [a, k] of [[m.instanceMatrix, 16], [m.look, 4]]) { a.clearUpdateRanges(); a.addUpdateRange(0, m.count * k); a.needsUpdate = true; } };

  // ---- the mosaic of the apse ----
  let icon = null;
  function mosaic(it) {
    if (!icon) {
      const paint = new T.CanvasTexture(paintTheotokos((w, h) => Object.assign(document.createElement("canvas"), { width: w, height: h })));
      paint.colorSpace = T.SRGBColorSpace; paint.anisotropy = 8;
      // It glows a little of itself, as gold ground does in a dark church.
      icon = new T.MeshLambertMaterial({ map: paint, emissive: 0xffffff, emissiveMap: paint, emissiveIntensity: 0.34 });
    }
    const k = it.scale, x = APSE.x * k, w = (APSE.w * k) / 2, y0 = APSE.y * k, y1 = y0 + APSE.h * k;
    const g = flat([["position", 3, [x, y0, w, x, y0, -w, x, y1, -w, x, y0, w, x, y1, -w, x, y1, w]], ["normal", 3, Array(6).fill([1, 0, 0]).flat()], ["uv", 2, [0, 0, 1, 0, 1, 1, 0, 0, 1, 1, 0, 1]]]);
    const m = new T.Mesh(g, icon); m.receiveShadow = true;
    m.position.set(it.x * PLOT, 0, it.y * PLOT); m.rotation.y = Math.atan2(it.s, it.c);
    return m;
  }

  // ---- the lighthouse's beam ----
  const glow = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, transparent: true, blending: T.AdditiveBlending, depthWrite: false, fog: false });
  function beamMesh(it) {
    const p = [], c = [], near = [0.032, 0.022, 0.009], L = 1000;
    for (const way of [1, -1]) for (const [a, b] of [[1, 0], [0, 1]]) for (const s of [1, -1]) {
      p.push(way * 3, 0, 0, way * L, a * s * 26, b * s * 46, way * L, 0, 0); c.push(...near, 0, 0, 0, 0.002, 0.001, 0);
    }
    const m = new T.Mesh(flat([["position", 3, p], ["color", 3, c]]), glow);
    m.position.set(it.x * PLOT, 52, it.y * PLOT); m.frustumCulled = false; m.renderOrder = 6;
    return m;
  }

  // ---- the world ----
  const fixed = [];                      // what a new model replaces
  let town = null, groups = [], life = null, moving = null, smokes = [], stale = true, dim = null, beam = null, country = null;
  const keepFixed = (o) => { fixed.push(o); scene.add(o); return o; };
  const drop = (o) => { scene.remove(o); forget(o); };

  function flat(arrays) {
    const g = new T.BufferGeometry();
    for (const [name, size, data] of arrays) g.setAttribute(name, new T.BufferAttribute(data instanceof Float32Array ? data : new Float32Array(data), size));
    return g;
  }

  function terrainMesh({ xs, ys, z, away }) {
    const W = xs.length, H = ys.length, n = (W - 1) * (H - 1) * 6, pos = new Float32Array(n * 3), nor = new Float32Array(n * 3), wild = new Float32Array(n);
    const up = new Float32Array(W * H * 3), far = new Float32Array(W * H);
    for (let j = 0; j < H; j++) for (let i = 0; i < W; i++) {
      const l = Math.max(0, i - 1), r = Math.min(W - 1, i + 1), t = Math.max(0, j - 1), b = Math.min(H - 1, j + 1);
      const dx = -(z[j * W + r] - z[j * W + l]) / ((xs[r] - xs[l]) * PLOT), dz = -(z[b * W + i] - z[t * W + i]) / ((ys[b] - ys[t]) * PLOT), k = Math.hypot(dx, 1, dz);
      up.set([dx / k, 1 / k, dz / k], (j * W + i) * 3); far[j * W + i] = Math.min(1, away(xs[i], ys[j]) / 1.4);
    }
    let o = 0;
    const put = (i, j) => { const k = j * W + i; pos.set([xs[i] * PLOT, z[k], ys[j] * PLOT], o * 3); nor.set(up.subarray(k * 3, k * 3 + 3), o * 3); wild[o++] = far[k]; };
    for (let j = 0; j < H - 1; j++) for (let i = 0; i < W - 1; i++) { put(i, j); put(i, j + 1); put(i + 1, j); put(i + 1, j); put(i, j + 1); put(i + 1, j + 1); }
    const m = new T.Mesh(flat([["position", 3, pos], ["normal", 3, nor], ["wild", 1, wild]]), land);
    m.receiveShadow = true;
    return m;
  }

  function seaMesh({ xs, ys, shore }) {
    const out = (l) => { const r = Array.from(l), far = r[r.length - 1] + 420; for (let v = r[r.length - 1], s = 14; v < far; s *= 1.22) { v += s; r.push(v); } return r; };
    const X = out(xs), Y = out(ys), pos = [], off = [];
    const D = Y.map((y) => X.map((x) => shore(x, y)));
    const put = (i, j) => { pos.push(X[i] * PLOT, SEA, Y[j] * PLOT); off.push(D[j][i]); };
    for (let j = 0; j < Y.length - 1; j++) for (let i = 0; i < X.length - 1; i++) {
      if (Math.max(D[j][i], D[j + 1][i], D[j][i + 1], D[j + 1][i + 1]) < -0.3) continue;
      put(i, j); put(i, j + 1); put(i + 1, j); put(i + 1, j); put(i, j + 1); put(i + 1, j + 1);
    }
    const m = new T.Mesh(flat([["position", 3, pos], ["off", 1, off]]), sea);
    m.frustumCulled = false; m.renderOrder = 1;
    return m;
  }

  // Paving is flat, whatever its corners, and faces up. What has a skirt goes
  // down into the water at its edges, and what is draped follows the ground.
  function pavingMesh(list, terrain) {
    const pos = [], nor = [], col = [], pat = [], lie = [];
    const put = (p, n, l, k, a) => { pos.push(...p); nor.push(...n); col.push(...l); pat.push(k); lie.push(a); };
    for (const g of list) {
      const p = g.p.map((q) => [q.x * PLOT, g.drape ? Math.max(0, terrain.at(q.x, q.y)) + 0.45 : g.up, q.y * PLOT]), l = linear(g.color);
      const up = (p[1][2] - p[0][2]) * (p[2][0] - p[0][0]) - (p[1][0] - p[0][0]) * (p[2][2] - p[0][2]) > 0;
      for (let i = 2; i < p.length; i++) for (const q of up ? [p[0], p[i - 1], p[i]] : [p[0], p[i], p[i - 1]]) put(q, [0, 1, 0], l, g.pat, g.lie || 0);
      if (!g.skirt) continue;
      const mx = p.reduce((v, q) => v + q[0], 0) / p.length, mz = p.reduce((v, q) => v + q[2], 0) / p.length, c = linear(tone(g.color, -0.15));
      for (let i = 0; i < p.length; i++) {
        const a = p[i], b = p[(i + 1) % p.length], d = Math.hypot(b[0] - a[0], b[2] - a[2]) || 1, n = [(b[2] - a[2]) / d, 0, -(b[0] - a[0]) / d], out = n[0] * (a[0] - mx) + n[2] * (a[2] - mz) > 0 ? 1 : -1, N = [n[0] * out, 0, n[2] * out];
        const A = [a[0], a[1] - g.skirt, a[2]], B = [b[0], b[1] - g.skirt, b[2]];
        for (const q of out > 0 ? [A, b, B, A, a, b] : [A, B, b, A, b, a]) put(q, N, c, PAT.ashlar, 0);
      }
    }
    const g = flat([["position", 3, pos], ["normal", 3, nor], ["color", 3, col], ["pat", 1, pat]]);
    g.setAttribute("lie", new T.BufferAttribute(new Float32Array(lie), 1));
    g.setAttribute("look", new T.InstancedBufferAttribute(new Float32Array([0, 1, 1, 0]), 4));
    const m = new T.InstancedMesh(g, stone, 1);
    m.setMatrixAt(0, new T.Matrix4()); m.frustumCulled = false; m.receiveShadow = true;
    return m;
  }

  function setModel(model, ruins = []) {
    while (fixed.length) drop(fixed.pop());
    town = buildTown(model, ruins);
    if (!country || country.of !== town.terrain) {
      if (country) country.meshes.forEach(drop);
      country = { of: town.terrain, meshes: [terrainMesh(town.terrain), seaMesh(town.terrain)] };
      scene.add(...country.meshes);
    }
    if (town.ground.length) keepFixed(pavingMesh(town.ground, town.terrain));
    for (const it of town.items) if (it.kind === "sophia") keepFixed(mosaic(it));
    const byShape = new Map();
    for (const it of town.items) {
      const id = [it.kind, it.roof, it.v].join("|");
      if (!byShape.has(id)) byShape.set(id, []);
      byShape.get(id).push(it);
    }
    groups = [...byShape.values()].map((list) => {
      const { kind, roof, v } = list[0], far = shape(kind, roof, v, false), near = shape(kind, roof, v, true), same = near.geometry.attributes.position.count - far.geometry.attributes.position.count < 60;
      const g = { kind, list, reach: near.reach, near: same ? null : keepFixed(many(near, Math.min(list.length, 700))), far: keepFixed(many(same ? near : far, list.length)), within: list[0].great ? 2600 : list[0].monument ? 750 : /^(tower|bastion|gate)$/.test(kind) ? 420 : NEAR, mass: kind === "tenement" ? keepFixed(many(shape("mass", 0, v, false), list.length)) : list[0].main ? keepFixed(many(shape(kind, roof, "block", false), list.length)) : null, massAt: list[0].main ? BLOCK_AT : MASS, until: PROPS[kind] || Infinity };
      g.speck = kind === "tenement" ? keepFixed(many(shape("speck", 0, v, false), list.length)) : null;
      for (const it of list) { it.X = it.x * PLOT; it.Z = it.y * PLOT; it.look = [0, it.lit, it.alpha, it.grime]; it.Y = it.up; it.T = it.tall; }
      g.tiles = tilesOf(list, near.reach);
      return g;
    });
    for (const g of groups) for (const m of [g.mass, g.speck]) if (m) m.castShadow = false;
    life = lifeOf(model, (x, y) => town.heights.floor(x, y) < 0.8);
    const mk = (kind, n) => keepFixed(many(shape(kind, 0, 0, true), n));
    beam = null; for (const it of town.items) if (it.beam) beam = keepFixed(beamMesh(it));
    const ships = life.ships.length + 1;
    moving = { ship: mk("ship", ships), galley: mk("galley", ships), boat: mk("boat", ships), gull: mk("gull", 5 * life.gulls.length + 1), folk: Object.fromEntries(FOLK.map((k) => [k, mk(k, life.people.filter((p) => p.picture === k).length + 1)])), rider: mk("rider", 48), quadriga: mk("quadriga", MOST_RACES), line: Object.fromEntries(LINERS.map((k) => [k, mk(k, IN_LINE)])), puff: mk("puff", MOST_SMOKES * PUFFS) };
    moving.puff.castShadow = moving.gull.castShadow = moving.puff.receiveShadow = false; moving.puff.material = mist; moving.puff.renderOrder = 5;
    smokes = town.smokes;
    setRings(); setColumns(); setLamps(); setDoors();
    towns.value.forEach((v, i) => { const c = model.empire.children.filter((n) => !n.absent)[i]; if (c) v.set(c.mid.x * PLOT, c.mid.y * PLOT, Math.max(c.a, c.b) * PLOT * 0.93, 0); else v.set(0, 0, 0, 0); });
    renderer.shadowMap.needsUpdate = stale = true;
    look(dim, null);
    return town;
  }

  // tilesOf puts copies that stand near each other together. A tile that is
  // out of the view is passed over in one step, and one that is far off is
  // copied as a whole: a world has tens of thousands of houses, and to ask
  // each of them in every picture took longer than to draw them.
  function tilesOf(list, reach) {
    const tiles = new Map(), T8 = 8 * PLOT;
    for (const it of list) { const k = Math.floor(it.X / T8) * 65536 + Math.floor(it.Z / T8); if (!tiles.has(k)) tiles.set(k, []); tiles.get(k).push(it); }
    return [...tiles.values()].map((items) => {
      const n = items.length, mid = (k) => items.reduce((v, it) => v + it[k], 0) / n, t = { items, x: mid("X"), y: mid("up"), z: mid("Z"), r: 0 };
      const m = { instanceMatrix: { array: new Float32Array(n * 16) }, look: { array: new Float32Array(n * 4) } };
      items.forEach((it, i) => { t.r = Math.max(t.r, Math.hypot(it.X - t.x, it.up - t.y, it.Z - t.z) + reach * it.scale * Math.max(1, it.tall)); place(m, i, it.X, it.Y, it.Z, it.c, it.s, it.scale, it.look, it.T); });
      t.places = m.instanceMatrix.array; t.looks = m.look.array;
      return t;
    });
  }

  // look says what is bright: everything, or only what is asked for. A resource
  // that is not lies low, as its own ground plan, so that nothing stands in
  // front of what is asked for. Until 2026-12-24 it was a dotted veil instead.
  const low = (n, great) => Boolean(dim && n && !great && !dim(n));
  function look(bright) {
    dim = bright; stale = true;
    if (town) for (const it of town.items) it.look[0] = it.node ? (!bright || bright(it.node) ? 0 : 1) : bright ? 0.62 : it.kind === "tenement" || it.kind === "farm" ? PLAIN : 0;
    for (const g of groups) for (const t of g.tiles) t.items.forEach((it, i) => {
      const k = low(it.node, it.great) ? LOW : 1;
      it.Y = it.up * k; it.T = it.tall * k;
      t.looks[i * 4] = it.look[0]; t.places[i * 16 + 5] = it.scale * it.T; t.places[i * 16 + 13] = it.Y;
    });
    dimRings();
  }

  // ---- connections ----
  // A ribbon is as wide on the screen from anywhere, with a pale edge, so that
  // it stands out from roofs and sea alike. Those of what is chosen are drawn a
  // second time, faintly, over whatever stands before them.
  const lens = { uRes: { value: new T.Vector3(1, 1, 0) }, uMpp: { value: 1 }, uFar: { value: 0 }, uFine: { value: 1 } };
  const ribbonOf = (veil) => new T.ShaderMaterial({
    transparent: true, depthWrite: false, depthTest: !veil, side: T.DoubleSide, uniforms: { ...lens, uVeil: { value: veil ? 0.3 : 1 } },
    vertexShader: `attribute vec3 dir; attribute vec4 info; attribute vec4 paint; attribute vec2 dash; uniform vec2 uRes; uniform float uMpp; varying vec4 vPaint; varying vec4 vInfo; varying float vDash;
void main() {
  vec4 a = projectionMatrix * viewMatrix * vec4(position, 1.), b = projectionMatrix * viewMatrix * vec4(position + dir, 1.);
  vec2 d = (b.xy * a.w - a.xy * b.w) * uRes; float l = length(d); d = l > 0. ? d / l : vec2(1., 0.);
  // info: side, width, how far on (both in pixels), and metres along the way.
  // One that is short on the screen is thinner, and its arrow smaller.
  float small = clamp(dash.y / (uMpp * 150.), dash.x < 0. ? .3 : .45, 1.);
  vec2 off = (vec2(-d.y, d.x) * info.x * info.y * .5 + d * info.z) * small;
  a.xy += off * 2. / uRes * a.w; vPaint = paint; vInfo = info; vInfo.y *= small; vDash = dash.x; gl_Position = a;
}`,
    fragmentShader: `uniform float uMpp; uniform float uVeil; varying vec4 vPaint; varying vec4 vInfo; varying float vDash;
void main() {
  vec3 c = vPaint.rgb;
  if (vDash >= 0.) {
    float px = abs(vInfo.x) * vInfo.y * .5, edge = vInfo.y * .5 - max(1., vInfo.y * .24), on = vDash < 1. ? step(fract(vInfo.w / (uMpp * 26.)), vDash) : 1.;
    c = mix(vec3(.96, .88, .68), c, on * (1. - smoothstep(edge - .6, edge + .4, px)));
  }
  gl_FragColor = vec4(c, vPaint.a * uVeil);
  #include <colorspace_fragment>
}` });
  const ribbon = ribbonOf(false), through = ribbonOf(true);
  let ribbons = [];
  const clearOf = (list) => { for (const m of list) { scene.remove(m); m.geometry.dispose(); } list.length = 0; };
  // setArcs is given each ribbon with its strength, and whether it is chosen.
  function setArcs(list) {
    clearOf(ribbons);
    const slim = thin(list.length);
    const room = [0, 0]; for (const a of list) room[a.chosen ? 1 : 0] += a.pts.length;
    const sets = [new Strip(room[0], list.length), new Strip(room[1], list.length)];
    for (const a of list) {
      const set = sets[a.chosen ? 1 : 0], p = a.pts, wide = (a.built ? 9 : 7) * (small ? 0.8 : 1) * (a.chosen ? 1.35 : slim) * (a.chosen ? 1 : a.strength < 0.5 ? 0.8 : 1) * thick(a), hue = [...linear(tone(parseInt(a.style.color.slice(1), 16), 0.12)), a.strength], pale = [0.9, 0.8, 0.55, a.strength];
      const on = a.style.dash.length ? Math.max(0.3, a.style.dash[0] / (a.style.dash[0] + a.style.dash[1])) : 1;
      // Two corners for each point, which the pieces before and after it share.
      let far = 0, dx = 0, dy = 0, dz = 0;
      for (let i = 0; i < p.length; i++) {
        const u = p[Math.max(0, i - 1)], v = p[Math.min(p.length - 1, i + 1)], d = Math.hypot(v.x - u.x, v.y - u.y, v.z - u.z) || 1;
        dx = (v.x - u.x) / d; dy = (v.y - u.y) / d; dz = (v.z - u.z) / d;
        if (i) far += Math.hypot(p[i].x - u.x, p[i].y - u.y, p[i].z - u.z);
        const k = set.add(p[i], dx, dy, dz, -1, wide, 0, far, hue, on, a.long); set.add(p[i], dx, dy, dz, 1, wide, 0, far, hue, on, a.long);
        if (i) { set.face(k - 2, k - 1, k + 1); set.face(k - 2, k + 1, k); }
      }
      // The head of an arrow where it ends, as large from anywhere, and one at
      // each end of a bundle that runs both ways.
      const head = (e, dx, dy, dz) => { for (const [w, back, tip, c] of [[wide * 3.6, -wide * 2.2, wide * 1.3, pale], [wide * 2.4, -wide * 1.8, wide * 0.6, hue]]) { const k = set.add(e, dx, dy, dz, -1, w, back, 0, c, -1, a.long); set.add(e, dx, dy, dz, 1, w, back, 0, c, -1, a.long); set.add(e, dx, dy, dz, 0, w, tip, 0, c, -1, a.long); set.face(k, k + 1, k + 2); } };
      head(p[p.length - 1], dx, dy, dz);
      if (a.both) { const d = Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y, p[0].z - p[1].z) || 1; head(p[0], (p[0].x - p[1].x) / d, (p[0].y - p[1].y) / d, (p[0].z - p[1].z) / d); }
    }
    const show = (set, material, order) => { if (!set.n) return; const m = new T.Mesh(set.mesh(), material); m.renderOrder = order; m.frustumCulled = false; scene.add(m); ribbons.push(m); };
    show(sets[1], through, 6); show(sets[0], ribbon, 7); show(sets[1], ribbon, 8);
  }
  // A Strip collects ribbons: `points` in all, and an arrowhead at each end.
  function Strip(points, arcs) {
    const n = points ? points * 2 + arcs * 12 : 0;
    this.n = 0; this.faces = 0; this.index = new Uint32Array(points ? points * 6 + arcs * 12 : 0);
    this.position = new Float32Array(n * 3); this.dir = new Float32Array(n * 3); this.info = new Float32Array(n * 4); this.paint = new Float32Array(n * 4); this.dash = new Float32Array(n * 2);
  }
  Strip.prototype.add = function (p, dx, dy, dz, side, wide, back, far, hue, on, long) {
    const n = this.n++, a = n * 3, b = n * 4, c = n * 2;
    this.position[a] = p.x; this.position[a + 1] = p.y; this.position[a + 2] = p.z; this.dir[a] = dx; this.dir[a + 1] = dy; this.dir[a + 2] = dz;
    this.info[b] = side; this.info[b + 1] = wide; this.info[b + 2] = back; this.info[b + 3] = far;
    this.paint[b] = hue[0]; this.paint[b + 1] = hue[1]; this.paint[b + 2] = hue[2]; this.paint[b + 3] = hue[3]; this.dash[c] = on; this.dash[c + 1] = long;
    return n;
  };
  Strip.prototype.face = function (a, b, c) { this.index[this.faces++] = a; this.index[this.faces++] = b; this.index[this.faces++] = c; };
  Strip.prototype.mesh = function () {
    const g = new T.BufferGeometry();
    for (const [k, size] of [["position", 3], ["dir", 3], ["info", 4], ["paint", 4], ["dash", 2]]) g.setAttribute(k, new T.BufferAttribute(this[k].subarray(0, this.n * size), size));
    g.setIndex(new T.BufferAttribute(this.index.subarray(0, this.faces), 1)); return g;
  };

  // ---- what is a resource ----
  // A ring of light in the cloud's colour lies round the foot of every
  // resource. Scenery has none. From high up it shows through the roofs, and is
  // never smaller than can be seen.
  const ringOf = (veil) => new T.ShaderMaterial({
    transparent: true, depthWrite: false, depthTest: !veil, polygonOffset: true, polygonOffsetFactor: -6, polygonOffsetUnits: -12, uniforms: lens,
    vertexShader: `attribute vec4 at; attribute vec4 paint; uniform float uMpp; varying vec2 vAt; varying vec4 vPaint; varying float vHalf;
void main() { vHalf = max(${(PLOT * 0.62).toFixed(1)}, uMpp * 7.); vec2 q = at.xy * vHalf * 1.5; vAt = at.xy * 1.5; vPaint = paint;
  gl_Position = projectionMatrix * viewMatrix * vec4(position + vec3(q.x * at.z + q.y * at.w, 0., q.x * at.w * -1. + q.y * at.z), 1.); }`,
    fragmentShader: `uniform float uFar; uniform float uMpp; varying vec2 vAt; varying vec4 vPaint; varying float vHalf;
void main() { vec2 q = abs(vAt) - .8; float d = length(max(q, 0.)) + min(max(q.x, q.y), 0.) - .2, line = max(.085, uMpp * 1.6 / vHalf);
  float a = max(1. - smoothstep(line * .6, line, abs(d)), .55 * (1. - smoothstep(0., .5, abs(d))) * step(0., d) + .22 * step(d, 0.));
  a *= vPaint.a${veil ? " * uFar" : ""}; if (a < .01) discard; gl_FragColor = vec4(mix(vPaint.rgb, vec3(1.), .35 * (1. - smoothstep(0., line * .5, abs(d)))), a);
  #include <colorspace_fragment>
}` });
  const halo = ringOf(false), haloFar = ringOf(true);
  let rings = [], ringed = [];
  function setRings() {
    clearOf(rings);
    ringed = town.plots;
    if (!ringed.length) return;
    const n = ringed.length * 6, pos = new Float32Array(n * 3), at = new Float32Array(n * 4), paint = new Float32Array(n * 4); let k = 0;
    for (const it of ringed) {
      const y = Math.max(0, town.terrain.at(it.X / PLOT, it.Z / PLOT)) + 1.1, c = linear(glowOf(it.node));
      for (const [u, v] of [[-1, -1], [-1, 1], [1, 1], [-1, -1], [1, 1], [1, -1]]) { pos.set([it.X, y, it.Z], k * 3); at.set([u, v, it.c, it.s], k * 4); paint.set([...c, it.alpha < 0.6 ? 0.5 : 1], k * 4); k++; }
    }
    const g = flat([["position", 3, pos], ["at", 4, at], ["paint", 4, paint]]);
    for (const [m, order] of [[halo, 3], [haloFar, 5]]) { const o = new T.Mesh(g, m); o.renderOrder = order; o.frustumCulled = false; scene.add(o); rings.push(o); }
  }
  function dimRings() {
    if (!rings.length) return;
    const a = rings[0].geometry.attributes.paint;
    ringed.forEach((it, i) => { const v = (it.alpha < 0.6 ? 0.5 : 1) * (!dim || dim(it.node) ? 1 : 0.12); for (let k = 0; k < 6; k++) a.array[(i * 6 + k) * 4 + 3] = v; });
    a.needsUpdate = true;
    if (doors.length) { const d = doors[0].geometry.attributes.at; doored.forEach((it, i) => { for (let k = 0; k < 6; k++) d.array[(i * 6 + k) * 4 + 2] = !dim || dim(it.node) ? it.lit : 0; }); d.needsUpdate = true; }
    if (!columns.length) return;
    const c = columns[0].geometry.attributes.paint;
    columned.forEach((it, i) => { const v = !dim || dim(it.node) ? 1 : 0.1; for (let k = 0; k < 6; k++) c.array[(i * 6 + k) * 4 + 3] = v; });
    c.needsUpdate = true;
  }

  // ---- the lamps at night ----
  // The flame of every street lamp, and its light on the paving. A flame is
  // never smaller than can be seen, so the avenue is a string of lights.
  const flames = new T.ShaderMaterial({
    transparent: true, depthWrite: false, blending: T.AdditiveBlending, uniforms: { ...lens, uTime: clock },
    vertexShader: `attribute vec4 at; uniform vec2 uRes; uniform float uFine; varying vec3 vAt;
void main() { vAt = vec3(at.xy, at.z); vec4 p = projectionMatrix * viewMatrix * vec4(position + (at.z > .5 ? vec3(at.x, 0., at.y) * 11. : vec3(0.)), 1.);
  if (at.z < .5) p.xy += at.xy * max(2.6, 1.5 / uFine) * 2. / uRes * p.w; gl_Position = p; }`,
    fragmentShader: `uniform float uFine; varying vec3 vAt;
void main() { float d = length(vAt.xy); if (d > 1.) discard; float a = vAt.z > .5 ? .30 * (1. - d) * (1. - d) * (1. - smoothstep(1., 3., uFine)) : (pow(1. - d, 2.) * .9 + smoothstep(.42, .1, d)) * mix(1., .55, smoothstep(1., 4., uFine));
  gl_FragColor = vec4(mix(vec3(1., .50, .16), vec3(1., .84, .56), vAt.z > .5 ? 0. : smoothstep(.45, .05, d)) * a, 1.);
  #include <colorspace_fragment>
}` });
  // The light from the door of what works, on the street before it. Scenery has
  // none, nor what has failed or is stopped. See doorsOf.
  const doorway = new T.ShaderMaterial({
    transparent: true, depthWrite: false, blending: T.AdditiveBlending, side: T.DoubleSide, polygonOffset: true, polygonOffsetFactor: -4, polygonOffsetUnits: -8, uniforms: lens,
    vertexShader: `attribute vec4 at; varying vec3 vAt; void main() { vAt = at.xyz; gl_Position = projectionMatrix * viewMatrix * vec4(position, 1.); }`,
    fragmentShader: `uniform float uFine; varying vec3 vAt;
void main() { float wide = mix(.34, .95, vAt.y), a = (1. - smoothstep(.35, 1., abs(vAt.x) / wide)) * pow(1. - vAt.y, 1.4) * vAt.z * mix(1., 1.35, smoothstep(1., 4., uFine)); if (a < .01) discard;
  gl_FragColor = vec4(vec3(1., .54, .19) * a * .72, 1.);
  #include <colorspace_fragment>
}` });
  let lampLights = [], doors = [], doored = [];
  function setDoors() {
    clearOf(doors);
    doored = doorsOf(town);
    if (!doored.length) return;
    const pos = [], at = [];
    for (const d of doored) for (const i of [0, 1, 2, 0, 2, 3]) { const p = d.on[i]; pos.push(p.x, p.y, p.z); at.push(p.u, p.v, d.lit, 0); }
    const o = new T.Mesh(flat([["position", 3, pos], ["at", 4, at]]), doorway); o.renderOrder = 3; o.frustumCulled = false; o.visible = dark.value > 0; scene.add(o); doors.push(o);
  }
  function setLamps() {
    clearOf(lampLights);
    const list = town.items.filter((it) => it.kind === "lamp"), pos = [], at = [];
    if (!list.length) return;
    for (const it of list) for (const [y, z] of [[5.2 * it.scale, 0], [0.75, 1]]) for (const [u, v] of [[-1, -1], [1, -1], [1, 1], [-1, -1], [1, 1], [-1, 1]]) { pos.push(it.x * PLOT, it.up + y, it.y * PLOT); at.push(u, v, z, 0); }
    flames.side = T.DoubleSide;
    const o = new T.Mesh(flat([["position", 3, pos], ["at", 4, at]]), flames); o.renderOrder = 4; o.frustumCulled = false; o.visible = dark.value > 0; scene.add(o); lampLights.push(o);
  }

  // night puts out the sun and lights the moon and the lamps, or the reverse.
  function night(on) {
    if (dark.value === Number(on)) return;
    dark.value = Number(on);
    sunAt.value.set(...(on ? MOON : SUN)).normalize(); sun.position.set(...(on ? MOON : SUN)).multiplyScalar(1000);
    sun.color.set(on ? 0xa9c3ff : 0xffc27c); sun.intensity = on ? 1.55 : 4.7;
    air.color.set(on ? 0x7d95d6 : 0xb9c6ee); air.groundColor.set(on ? 0x4a4660 : 0xb98350); air.intensity = on ? 0.95 : 1.5;
    for (const l of [...lampLights, ...doors, ...glows]) l.visible = on;
    flatly.color.setScalar(on ? 1.5 : 1);
    stale = true;
  }

  // ---- the columns of light ----
  // Each is turned to the viewer and as high on the screen from anywhere. From
  // high up it shows through what stands before it, as the rings do.
  const beamOf = (veil) => new T.ShaderMaterial({
    transparent: true, depthWrite: false, depthTest: !veil, side: T.DoubleSide, uniforms: lens,
    vertexShader: `attribute vec4 at; attribute vec4 paint; uniform vec2 uRes; uniform float uFine; varying vec2 vAt; varying vec4 vPaint;
void main() { vAt = at.xy; vPaint = paint; vec4 p = projectionMatrix * viewMatrix * vec4(position + vec3(0., max(at.w, at.z * uFine) * at.y, 0.), 1.);
  p.x += at.x * max(5., 3.2 / uFine) * 2. / uRes.x * p.w; gl_Position = p; }`,
    fragmentShader: `uniform float uFar; varying vec2 vAt; varying vec4 vPaint;
void main() { float e = abs(vAt.x), a = (1. - smoothstep(.25, 1., e)) * mix(.92, .42, vAt.y) * vPaint.a${veil ? " * uFar" : ""}; if (a < .01) discard;
  gl_FragColor = vec4(mix(vPaint.rgb, vec3(1.), .45 * (1. - smoothstep(0., .4, e)) * (1. - vAt.y)), a);
  #include <colorspace_fragment>
}` });
  const pillar = beamOf(false), pillarFar = beamOf(true);
  let columns = [], columned = [];
  function setColumns() {
    clearOf(columns);
    columned = town.plots.filter((it) => columnOf(it.node));
    if (!columned.length) return;
    const n = columned.length * 6, pos = new Float32Array(n * 3), at = new Float32Array(n * 4), paint = new Float32Array(n * 4); let k = 0;
    for (const it of columned) {
      const c = columnOf(it.node), hue = linear(c.color);
      for (const [u, v] of [[-1, 0], [1, 0], [1, 1], [-1, 0], [1, 1], [-1, 1]]) { pos.set([it.X, it.top, it.Z], k * 3); at.set([u, v, c.px, columnHeight(c, 0)], k * 4); paint.set([...hue, 1], k * 4); k++; }
    }
    const g = flat([["position", 3, pos], ["at", 4, at], ["paint", 4, paint]]);
    for (const [m, order] of [[pillar, 6], [pillarFar, 9]]) { const o = new T.Mesh(g, m); o.renderOrder = order; o.frustumCulled = false; scene.add(o); columns.push(o); }
  }

  // ---- the mark on what is selected ----
  const flatly = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, polygonOffset: true, polygonOffsetFactor: -4, polygonOffsetUnits: -8 });
  const faintly = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, transparent: true, opacity: 0.4, depthTest: false, depthWrite: false });
  // At night the ring gives light of its own, on the ground round it.
  const shine = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, transparent: true, blending: T.AdditiveBlending, depthWrite: false, polygonOffset: true, polygonOffsetFactor: -3, polygonOffsetUnits: -6, toneMapped: false });
  let marks = [], glows = [];
  function setMark(n, scale) {
    clearOf(marks); clearOf(glows);
    if (!town || !n || !n.frame) return;
    const px = 1 / (scale * (128 / (PLOT * Math.SQRT2))), t = Math.max(1.2, 3 * px), k = 0.7, pos = [], col = []; // px: metres to a pixel
    const ring = n.at && !n.children.length ? [[-k, -k], [k, -k], [k, k], [-k, k]].map(([a, b]) => outOf({ ...n.frame, x: n.at.x, y: n.at.y }, a, b)) : n.poly, pts = [...ring, ring[0]].map((p) => [p.x * PLOT, p.y * PLOT]);
    const y = (x, z) => Math.max(0, town.terrain.at(x / PLOT, z / PLOT));
    for (const [w, hex, up] of [[2 * t, INK, 1.2], [1.15 * t, GOLD, 1.35]]) for (let i = 1; i < pts.length; i++) {
      const [a, b] = [pts[i - 1], pts[i]], d = Math.hypot(b[0] - a[0], b[1] - a[1]); if (!d) continue;
      const ux = (b[0] - a[0]) / d, uz = (b[1] - a[1]) / d, many = Math.max(1, Math.ceil(d / 14)), c = linear(hex);
      const on = (v, s) => { const x = a[0] + ux * v, z = a[1] + uz * v; return [x - uz * s * w / 2, y(x, z) + up, z + ux * s * w / 2]; };
      for (let j = 0; j < many; j++) { const p = j ? (d * j) / many : -w / 2, q = j === many - 1 ? d + w / 2 : (d * (j + 1)) / many; for (const [v, s] of [[p, 1], [p, -1], [q, -1], [p, 1], [q, -1], [q, 1]]) { pos.push(...on(v, s)); col.push(...c); } }
    }
    const lit = [], glow = [], wide = Math.max(6, 9 * px), full = linear(GOLD).map((v) => v * 0.42), none = [0, 0, 0], cx = pts.slice(1).reduce((n, q) => n + q[0], 0) / (pts.length - 1), cz = pts.slice(1).reduce((n, q) => n + q[1], 0) / (pts.length - 1);
    for (let i = 1; i < pts.length; i++) {
      const [a, b] = [pts[i - 1], pts[i]], d = Math.hypot(b[0] - a[0], b[1] - a[1]); if (!d) continue;
      const ux = (b[0] - a[0]) / d, uz = (b[1] - a[1]) / d, many = Math.max(1, Math.ceil(d / 14));
      // Outwards only: inside it is the ring that says which cloud it is of.
      const s = (cx - a[0]) * -uz + (cz - a[1]) * ux > 0 ? 1 : -1;
      for (let j = 0; j < many; j++) { const p = (d * j) / many, q = (d * (j + 1)) / many, at = (v, r) => { const x = a[0] + ux * v, z = a[1] + uz * v; lit.push(x - uz * s * r, y(x, z) + 1.1, z + ux * s * r); glow.push(...(r ? none : full)); }; for (const [v, r] of [[p, 0], [p, wide], [q, wide], [p, 0], [q, wide], [q, 0]]) at(v, r); }
    }
    { const m = new T.Mesh(flat([["position", 3, lit], ["color", 3, glow]]), shine); m.renderOrder = 3; m.frustumCulled = false; m.visible = dark.value > 0; scene.add(m); glows.push(m); }
    for (const [material, order] of [[flatly, 3], [faintly, 5]]) { const m = new T.Mesh(flat([["position", 3, pos], ["color", 3, col]]), material); m.renderOrder = order; m.frustumCulled = false; scene.add(m); marks.push(m); }
  }

  // ---- what moves ----
  const bare = [0, 1, 1, 0];
  let riders = [], races = [], waiting = new Map();
  function alive(t, cam) {
    clock.value = t;
    if (!life || !cam) return;
    const e0 = cam.eye;
    if (beam) { beam.rotation.y = t * 0.35; beam.visible = !dim && Math.hypot(e0.x - beam.position.x, e0.z - beam.position.z) > 700; }
    const e = cam.eye, count = { ship: 0, galley: 0, boat: 0 };
    for (const s of life.ships) { const p = shipAt(s, t); place(moving[s.picture], count[s.picture]++, p.x * PLOT, SEA + p.bob, p.y * PLOT, p.dx, -p.dy, 1.9, bare); }
    for (const k of Object.keys(count)) { moving[k].count = count[k]; push(moving[k]); }
    let n = 0;
    for (let f = 0; f < 5; f++) for (const g of life.gulls) { const T0 = t + f * 1.7 + g.r, p = gullAt(g, T0), q = gullAt(g, T0 + 0.1), d = Math.hypot(q.x - p.x, q.y - p.y) || 1; place(moving.gull, n++, p.x * PLOT + f * 7, 16 + p.up * 0.25 + f * 2, p.y * PLOT, (q.x - p.x) / d, -(q.y - p.y) / d, 1.1, bare); }
    moving.gull.count = n; push(moving.gull);
    const close = e.y < 320, seen5 = {};
    for (const k of FOLK) seen5[k] = 0;
    if (close) for (const h of life.people) {
      const p = personAt(h, t), X = p.x * PLOT, Z = p.y * PLOT;
      if ((X - e.x) ** 2 + (Z - e.z) ** 2 > 360 * 360) continue;
      place(moving.folk[h.picture], seen5[h.picture]++, X, 0.35 + p.up, Z, p.dx, -p.dy, 1.05 * h.size, [dim ? 0.7 : 0, WALKING + p.swing, 1, 0]);
    }
    for (const k of FOLK) { moving.folk[k].count = seen5[k]; if (seen5[k]) push(moving.folk[k]); }
    n = 0;
    for (const s of smokes) {
      if (n >= MOST_SMOKES * PUFFS) break;
      const X = s.x * PLOT, Z = s.y * PLOT, d2 = (X - e.x) ** 2 + (Z - e.z) ** 2;
      if (d2 > (s.dark ? 1800 : 500) ** 2 || (dim && !(s.node && dim(s.node)))) continue;
      for (let i = 0; i < PUFFS; i++) {
        const k = ((((t / (s.dark ? 7 : 5) + i / PUFFS + s.x * 0.37) % 1) + 1) % 1), size = (s.dark ? 2.2 : 0.8) * (0.5 + k * 1.7);
        place(moving.puff, n++, X + Math.sin(k * 4 + i) * 0.8 + k * (s.dark ? 9 : 4), s.up + k * (s.dark ? 24 : 9), Z - k * 3, 1, 0, size, [0, 1, (s.dark ? 0.75 : 0.42) * (1 - k) * Math.min(1, k * 8), s.dark ? 0.82 : 0.05]);
      }
    }
    moving.puff.count = n; push(moving.puff);
    n = 0;
    for (const r of riders.slice(0, 48)) {
      const g = unproject(r.x, r.y), X = g.x * PLOT, Z = g.y * PLOT, away = Math.hypot(X - e.x, e.y, Z - e.z), a = unproject(Math.cos(r.angle), Math.sin(r.angle) ), d = Math.hypot(a.x, a.y) || 1;
      place(moving.rider, n++, X, Math.max(0, town.terrain.at(g.x, g.y)) + 0.5, Z, a.x / d, -a.y / d, riderSize(away), [0, WALKING + Math.sin(t * 9 + n) * 0.5, 1, 0]);
    }
    moving.rider.count = n; push(moving.rider);
    n = 0;
    if (races.length) for (const it of town.items) {
      if (!it.main || it.kind !== "racecourse" || n >= MOST_RACES) continue;
      const r = races.find((x) => x.key === it.node.key); if (!r) continue;
      const k = it.scale, g = { x: r.x * k, z: r.z * k };
      place(moving.quadriga, n++, it.x * PLOT + g.x * it.c + g.z * it.s, Math.max(0, town.terrain.at(it.x, it.y)) + it.up + 0.3, it.y * PLOT - g.x * it.s + g.z * it.c, r.dx * it.c + r.dz * it.s, r.dx * it.s - r.dz * it.c, 1.15 * k, bare);
    }
    moving.quadriga.count = n; push(moving.quadriga);
    // The messages that wait, as people before their queue. Nobody moves: each
    // is there until the server says that the message is not.
    const inLine = Object.fromEntries(LINERS.map((k) => [k, 0]));
    if (waiting.size && e.y < 420) for (const it of town.items) {
      if (!it.main || it.kind !== "steps" || (it.X - e.x) ** 2 + (it.Z - e.z) ** 2 > 420 * 420) continue;
      const k = it.scale, low = Math.max(0, town.terrain.at(it.x, it.y)) + it.up;
      for (const p of peopleOf(waiting.get(it.node.key))) if (inLine[p.who] < IN_LINE) place(moving.line[p.who], inLine[p.who]++, it.X + (p.x * it.c + p.z * it.s) * k, low + p.y * k, it.Z + (p.z * it.c - p.x * it.s) * k, p.dx * it.c + p.dz * it.s, p.dx * it.s - p.dz * it.c, TALL * k, dim && !dim(it.node) ? [0.7, 1, 1, 0] : bare);
    }
    for (const k of LINERS) { moving.line[k].count = inLine[k]; if (inLine[k]) push(moving.line[k]); }
  }

  // ---- the picture ----
  const frustum = new T.Frustum(), pm = new T.Matrix4(), ball = new T.Sphere(), eye = new T.Vector3(), at = new T.Vector3();
  let seen = "";
  function sort(cam) {
    const id = [cam.eye.x, cam.eye.y, cam.eye.z, cam.look.x, cam.look.y, cam.look.z, cam.view.width, cam.view.height, cam.shift, cam.lift].join();
    if (id === seen && !stale) return;
    const fresh = stale; seen = id; stale = false;
    // High over the empire nearly all of it is in view. Then nothing is left out
    // and, while the same tiles are drawn the same way, nothing is copied to the
    // graphics card again: that cost more than drawing the rest.
    const above = cam.dist > HIGH;
    pm.multiplyMatrices(camera.projectionMatrix, camera.matrixWorldInverse); frustum.setFromProjectionMatrix(pm);
    const e = cam.eye;
    for (const g of groups) {
      // From very high up the shadow of a tree is less than a pixel.
      if (PROPS[g.kind]) g.far.castShadow = cam.dist < 1800 && PROPS[g.kind] > 1000;
      const high = above && g.within <= HIGH; // the great church keeps her windows
      if (high) {
        let way = "h"; for (const t of g.tiles) { const D = Math.hypot(t.x - e.x, t.y - e.y, t.z - e.z); way += D > g.until ? 0 : g.speck && D > SPECK ? 3 : g.mass && D > g.massAt ? 2 : 1; }
        if (way === g.way && !fresh) continue;
        g.way = way;
      } else g.way = "";
      let a = 0, b = 0, c = 0, z = 0, at = 0;
      if (g.speck) g.speck.count = 0;
      const room = g.near ? g.near.instanceMatrix.count : 0;
      for (const t of g.tiles) {
       if (high) {
         const how = g.way[++at]; if (how === "0") continue;
         const m = how === "3" ? g.speck : how === "2" ? g.mass : g.far, i = how === "3" ? z : how === "2" ? c : b;
         m.instanceMatrix.array.set(t.places, i * 16); m.look.array.set(t.looks, i * 4);
         if (how === "3") z += t.items.length; else if (how === "2") c += t.items.length; else b += t.items.length;
         continue;
       }
       const D = Math.hypot(t.x - e.x, t.y - e.y, t.z - e.z), from = D - t.r, to = D + t.r;
       if (from > g.until) continue;
       ball.center.set(t.x, t.y, t.z); ball.radius = t.r + (from < 700 ? 90 : 0);
       if (!frustum.intersectsSphere(ball)) continue;
       const all = from > 700 && to <= g.until && (!g.near || from >= g.within) ? (!g.mass || to <= g.massAt ? g.far : from > g.massAt ? g.mass : null) : null;
       if (all) {
         const i = all === g.far ? b : c;
         all.instanceMatrix.array.set(t.places, i * 16); all.look.array.set(t.looks, i * 4);
         if (all === g.far) b += t.items.length; else c += t.items.length;
         continue;
       }
       for (const it of t.items) {
        const dx = it.X - e.x, dz = it.Z - e.z, dy = it.up - e.y, d = Math.sqrt(dx * dx + dy * dy + dz * dz);
        if (d > g.until) continue;
        ball.center.set(it.X, it.up, it.Z); ball.radius = g.reach * it.scale * Math.max(1, it.tall) + (d < 700 ? 90 : 0); // the shadow of what is just outside still falls inside
        if (!frustum.intersectsSphere(ball)) continue;
        if (g.near && d < g.within && a < room) place(g.near, a++, it.X, it.Y, it.Z, it.c, it.s, it.scale, it.look, it.T);
        else if (g.mass && d > g.massAt) place(g.mass, c++, it.X, it.Y, it.Z, it.c, it.s, it.scale, it.look, it.T);
        else place(g.far, b++, it.X, it.Y, it.Z, it.c, it.s, it.scale, it.look, it.T);
       }
      }
      if (g.near) { g.near.count = a; if (a) push(g.near); }
      if (z) { g.speck.count = z; push(g.speck); }
      if (g.mass) { g.mass.count = c; if (c) push(g.mass); }
      g.far.count = b; if (b) push(g.far);
    }
  }

  function draw(cam) {
    if (lost || !town) return;
    const { eye: e, look: l, view, dist } = cam;
    camera.fov = (cam.fov * 180) / Math.PI; camera.aspect = view.width / view.height;
    camera.near = Math.min(30, Math.max(0.4, (e.y - town.heights.floor(e.x / PLOT, e.z / PLOT)) * 0.25)); camera.far = 26000;
    camera.position.copy(eye.set(e.x, e.y, e.z)); camera.lookAt(at.set(l.x, l.y, l.z));
    camera.updateProjectionMatrix();
    camera.projectionMatrix.elements[8] = (-2 * cam.shift) / view.width; camera.projectionMatrix.elements[9] = (2 * cam.lift) / view.height; camera.projectionMatrixInverse.copy(camera.projectionMatrix).invert();
    camera.updateMatrixWorld();
    scene.fog.near = 120 + dist * 0.75; scene.fog.far = 4800 + dist * 3; sea.uniforms.uFog.value.set(scene.fog.near, scene.fog.far, 0);
    sun.shadow.camera.far = Math.min(4200, 420 + dist * 2.4);
    lens.uRes.value.set(view.width, view.height, 0); lens.uMpp.value = 2 ** (Math.round(Math.log2((dist * 2 * Math.tan(cam.fov / 2)) / view.height) * 2) / 2);
    lens.uFine.value = (dist * 2 * Math.tan(cam.fov / 2)) / view.height;
    lens.uFar.value = 0.9 * Math.min(1, Math.max(0, (dist - 700) / 900));
    sort(cam);
    renderer.info.reset();
    renderer.render(scene, camera);
  }

  // portrait draws one building for the legend, in a corner of the canvas
  // that the next picture covers again.
  function portrait(kind, roof, w = 192, h = 220) {
    const s = shape(kind, roof, 0, true), stage = new T.Scene(), m = many(s, 1), c = new T.PerspectiveCamera(24, w / h, 1, 2000), r = Math.max(9, s.top * 0.62, s.wide * 0.98);
    place(m, 0, 0, 0, 0, 1, 0, 1, bare); m.count = 1; push(m);
    const day = new T.SunLight(0xffdca6, 3.4); day.position.set(...SUN);
    stage.background = new T.Color(0xdcb964); stage.add(m, day, new T.HemisphereLight(0xcfd9f2, 0xb08a5c, 1.6));
    c.position.set(r * 3.6, r * 2.9, r * 4.6); c.lookAt(0, s.top * 0.42, 0);
    const k = renderer.getPixelRatio(), was = dark.value; dark.value = 0;
    renderer.setViewport(0, 0, w / k, h / k); renderer.setScissor(0, 0, w / k, h / k); renderer.setScissorTest(true);
    renderer.render(stage, c);
    const out = Object.assign(document.createElement("canvas"), { width: w, height: h });
    out.getContext("2d").drawImage(canvas, 0, canvas.height - h, w, h, 0, 0, w, h);
    renderer.setScissorTest(false); renderer.setViewport(0, 0, canvas.width / k, canvas.height / k);
    forget(m); day.dispose(); dark.value = was;
    return out;
  }

  const api = {
    setModel, setArcs, setMark, look, night, alive, draw, canvas, portrait, world: true, onRestored: null,
    riders: (list) => { riders = list; },
    // races are the functions that run now: [{ key, x, z, dx, dz }], in metres of their plots.
    races: (list) => { races = list; },
    // queues are the messages that wait now: see map-queue.js.
    queues: (map) => { waiting = map; },
    town: () => town,
    pick(cam, sx, sy) {
      const d = cam.ray(sx, sy); let best = null, near = Infinity;
      for (const b of town.boxes) {
        if (!b.node) continue;
        const far = hitBox(cam.eye, d, low(b.node, b.great) ? { ...b, top: b.top * LOW } : b);
        if (far < near) { near = far; best = b.node; }
      }
      return best;
    },
    renderer: () => "webgl (three.js)",
    cost: () => ({ calls: renderer.info.render.calls, triangles: renderer.info.render.triangles }),
    finish: () => { const g = renderer.getContext(); g.readPixels(0, 0, 1, 1, g.RGBA, g.UNSIGNED_BYTE, new Uint8Array(4)); },
    // sharp draws with so many pixels to a point from the next picture on.
    full: () => Math.min(small ? 1.5 : 2, window.devicePixelRatio || 1),
    sharp(ratio) { if (renderer.getPixelRatio() !== ratio) renderer.setPixelRatio(ratio); },
    resize(w, h) { renderer.setPixelRatio(api.full()); renderer.setSize(Math.max(1, w), Math.max(1, h)); stale = true; },
  };
  return api;
}

// A rider is as big as life close by, and big enough to be seen from far.
export const riderSize = (away) => Math.min(26, Math.max(1.1, away / 75));
export const pointOf = (x, z) => project(x / PLOT, z / PLOT);
