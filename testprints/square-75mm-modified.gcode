; Test print: single-line outline of a 75 x 75 mm square, centred on a
; 200 x 200 mm bed (corners at X/Y 62.5 and 137.5), one layer.
;
; Nozzle 0.4 mm, filament 1.75 mm, layer 0.2 mm, line width 0.4 mm
; Hotend 220 C, bed 60 C, speeds at most 80 mm/s
;
; Extrusion: 0.4 x 0.2 mm line / (pi x 0.875^2 = 2.4053 mm^2 filament)
;            = 0.033260 mm of filament per mm of line, 2.4945 mm per side

; --- setup ---
M140 S60            ; bed to 60 C
M104 S220           ; hotend to 220 C, heating alongside the bed
M190 S60            ; wait for the bed
G21                 ; millimetres
G90                 ; absolute positions
M82                 ; absolute extrusion
M107                ; part fan off for the first layer
G28                 ; home all axes
M420 L0             ; load the stored mesh (slot 0)
M420 S1             ; enable bed leveling
G1 Z10 F600         ; lift clear of the bed
G1 X10 Y20 F4800    ; to the purge line start (front left)
M109 S220           ; wait for the hotend (quick if it is already there)

; --- purge line along the left edge, primes the nozzle ---
G92 E0
G1 Z0.3 F600
G1 X10 Y120 E5.0 F1500
G1 Z1.0 F600        ; lift off the purge line
G92 E0

; --- the square ---
G1 X62.5 Y62.5 F4800        ; travel to the front-left corner
G1 Z0.2 F600                ; first layer height
G1 X137.5 Y62.5 E2.4945 F1800   ; front edge (30 mm/s)
G1 X137.5 Y137.5 E4.9890        ; right edge
G1 X62.5 Y137.5 E7.4835         ; back edge
G1 X62.5 Y62.5 E9.9780          ; left edge, closes the square

; --- finish ---
;G1 E9.1780 F2400    ; retract 0.8 mm
G1 Z10 F600         ; lift off the print
M104 S0             ; hotend off
;M140 S0             ; bed off
M107                ; fan off
G1 X10 Y190 F4800   ; park out of the way
M84                 ; steppers off
