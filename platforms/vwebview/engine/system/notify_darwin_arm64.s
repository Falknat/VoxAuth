#include "textflag.h"

// presentAll — userNotificationCenter:willPresentNotification:withCompletionHandler:
// x0 self, x1 _cmd, x2 центр, x3 уведомление, x4 блок завершения. Зовёт блок
// с «показывать всё»: баннер, список, звук, наклейка. Система зовёт метод
// со своего потока, поэтому в Go он не заходит.
TEXT presentAll<>(SB),NOSPLIT|NOFRAME,$0
	MOVD	R4, R0
	MOVD	$27, R1 // UNNotificationPresentationOption: Badge 1 | Sound 2 | List 8 | Banner 16
	MOVD	16(R0), R16
	JMP	(R16)
GLOBL	·presentAllABI0(SB), RODATA, $8
DATA	·presentAllABI0(SB)/8, $presentAll<>(SB)
